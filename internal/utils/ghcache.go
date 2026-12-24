package utils

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

const (
	defaultGHCacheTTL          = 60 * time.Second
	defaultGHCacheMaxEntries   = 16
	defaultGHCacheMaxEntrySize = 2 << 20  // 2 MiB
	defaultGHCacheMaxReadBytes = 16 << 20 // 16 MiB
)

type ghCacheEntry struct {
	etag      string
	body      []byte
	fetchedAt time.Time
}

type ghInflightCall struct {
	done   chan struct{}
	body   []byte
	status int
	err    error
}

// GitHubCache — потокобезопасный двухуровневый кеш ответов GitHub API без
// фоновых горутин:
//  1. В пределах freshTTL (при !forceRefresh) возвращает копию тела из памяти
//     за 0 сетевых запросов, защищая анонимную квоту 60 req/h на IP.
//  2. По истечении freshTTL или при forceRefresh отправляет условный запрос с
//     If-None-Match (ETag), обновляет fetchedAt на 304 Not Modified и
//     коалесцирует параллельные обращения к одному flightKey через singleflight.
type GitHubCache struct {
	mu            sync.Mutex
	entries       map[string]ghCacheEntry
	inflight      map[string]*ghInflightCall
	freshTTL      time.Duration
	maxEntries    int
	maxEntryBytes int
	now           func() time.Time
}

// DefaultGitHubCache — общий кеш GitHub API для панели и сервисов ядер.
var DefaultGitHubCache = NewGitHubCache(defaultGHCacheTTL, defaultGHCacheMaxEntries, defaultGHCacheMaxEntrySize)

// NewGitHubCache создаёт кеш с заданными сроком свежести, числом записей и
// предельным размером кешируемого ответа.
func NewGitHubCache(freshTTL time.Duration, maxEntries, maxEntryBytes int) *GitHubCache {
	if maxEntries <= 0 {
		maxEntries = defaultGHCacheMaxEntries
	}
	if maxEntryBytes <= 0 {
		maxEntryBytes = defaultGHCacheMaxEntrySize
	}
	return &GitHubCache{
		entries:       make(map[string]ghCacheEntry),
		inflight:      make(map[string]*ghInflightCall),
		freshTTL:      freshTTL,
		maxEntries:    maxEntries,
		maxEntryBytes: maxEntryBytes,
		now:           time.Now,
	}
}

// Clear сбрасывает закешированные записи (используется в тестовых швах и при
// явной очистке состояния).
func (c *GitHubCache) Clear() {
	c.mu.Lock()
	c.entries = make(map[string]ghCacheEntry)
	c.mu.Unlock()
}

// Get возвращает тело ответа GitHub API для url, HTTP-статус и ошибку.
// При !forceRefresh и свежей записи (< freshTTL) сеть не вызывается.
// При forceRefresh == true или устаревшей записи отправляется запрос с
// Accept: application/vnd.github+json и If-None-Match (если ETag сохранён);
// ответ 304 Not Modified возвращает копию кешированного тела со статусом 200 OK.
// Ответы 4xx/5xx не кешируются и не затирают ранее сохранённую валидную запись.
func (c *GitHubCache) Get(ctx context.Context, client *http.Client, url string, forceRefresh bool, maxReadBytes int64) ([]byte, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if client == nil {
		client = SafeHTTPSClient(15 * time.Second)
	}
	if maxReadBytes <= 0 {
		maxReadBytes = defaultGHCacheMaxReadBytes
	}

	fresh, hit, call, existing, hasEntry, leader := c.acquireFlight(url, forceRefresh)
	if hit {
		return fresh, http.StatusOK, nil
	}
	if leader {
		flightTimeout := 30 * time.Second
		if client.Timeout > flightTimeout {
			flightTimeout = client.Timeout
		}
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), flightTimeout)
		go func() {
			defer cancel()
			defer func() {
				c.mu.Lock()
				delete(c.inflight, url)
				close(call.done)
				c.mu.Unlock()
			}()
			call.body, call.status, call.err = c.fetchAndCache(fetchCtx, client, url, existing, hasEntry, maxReadBytes)
		}()
	}
	return waitGHFlight(ctx, call)
}

func (c *GitHubCache) acquireFlight(url string, forceRefresh bool) (fresh []byte, hit bool, call *ghInflightCall, entry ghCacheEntry, hasEntry, leader bool) {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, hasEntry = c.entries[url]
	if !forceRefresh && hasEntry && c.freshTTL > 0 && now.Sub(entry.fetchedAt) < c.freshTTL {
		cp := make([]byte, len(entry.body))
		copy(cp, entry.body)
		return cp, true, nil, entry, hasEntry, false
	}

	if busyCall, busy := c.inflight[url]; busy {
		return nil, false, busyCall, entry, hasEntry, false
	}

	call = &ghInflightCall{done: make(chan struct{})}
	c.inflight[url] = call
	return nil, false, call, entry, hasEntry, true
}

func waitGHFlight(ctx context.Context, call *ghInflightCall) ([]byte, int, error) {
	select {
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	case <-call.done:
		if call.err != nil {
			return nil, call.status, call.err
		}
		if call.status == 0 {
			return nil, 0, errors.New("GitHub API request aborted")
		}
		cp := make([]byte, len(call.body))
		copy(cp, call.body)
		return cp, call.status, nil
	}
}

func (c *GitHubCache) fetchAndCache(ctx context.Context, client *http.Client, url string, cached ghCacheEntry, hasEntry bool, maxReadBytes int64) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if hasEntry && cached.etag != "" {
		req.Header.Set("If-None-Match", cached.etag)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && hasEntry {
		return c.touchNotModified(url, resp.Header.Get("ETag"), cached.body), http.StatusOK, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("GitHub API: %s", resp.Status)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReadBytes+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if int64(len(data)) > maxReadBytes {
		return nil, resp.StatusCode, fmt.Errorf("GitHub API response exceeds %d bytes", maxReadBytes)
	}

	c.storeEntry(url, resp.Header.Get("ETag"), data)
	return data, http.StatusOK, nil
}

func (c *GitHubCache) touchNotModified(url, newETag string, fallbackBody []byte) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cur, ok := c.entries[url]; ok {
		cur.fetchedAt = c.now()
		if newETag != "" {
			cur.etag = newETag
		}
		c.entries[url] = cur
		return append([]byte(nil), cur.body...)
	}
	return append([]byte(nil), fallbackBody...)
}

func (c *GitHubCache) storeEntry(url, etag string, data []byte) {
	if len(data) > c.maxEntryBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[url]; !exists && len(c.entries) >= c.maxEntries {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range c.entries {
			if oldestKey == "" || v.fetchedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.fetchedAt
			}
		}
		if oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[url] = ghCacheEntry{
		etag:      etag,
		body:      append([]byte(nil), data...),
		fetchedAt: c.now(),
	}
}
