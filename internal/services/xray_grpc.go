package services

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/shisui1511/xkeen-control-panel/internal/xrayapi"
)

var (
	// ErrKernelNotXray is returned when Acquire is called while Xray is not the active kernel.
	ErrKernelNotXray = errors.New("Xray is not the active kernel")
	// ErrServiceStopped is returned when Acquire is called after Stop().
	ErrServiceStopped = errors.New("Xray gRPC service stopped")
)

// defaultXrayGRPCIdleDuration — пауза простоя перед закрытием grpc.ClientConn.
// Меньше периода опроса LimitsService (10 с), чтобы соединение закрывалось между
// опросами, а не висело открытым бесконечно.
const defaultXrayGRPCIdleDuration = 5 * time.Second

// grpcConnSlot держит одно открытое gRPC-соединение с его адресом и счётчиком
// активных держателей. При смене целевого адреса старый слот помечается retired
// и закрывается, как только освободится последний активный RPC.
type grpcConnSlot struct {
	conn    *grpc.ClientConn
	addr    string
	refs    int
	retired bool
}

// XrayGRPCService manages an on-demand, reference-counted gRPC connection to Xray.
type XrayGRPCService struct {
	addr           string
	addrResolver   func() string
	mu             sync.Mutex
	slot           *grpcConnSlot
	idleTimer      *time.Timer
	idleDuration   time.Duration
	stopped        bool
	activeKernelFn func() string
}

// NewXrayGRPCService creates a new XrayGRPCService for the given target address.
func NewXrayGRPCService(addr string) *XrayGRPCService {
	return &XrayGRPCService{
		addr:         addr,
		idleDuration: defaultXrayGRPCIdleDuration,
	}
}

// SetActiveKernelFunc sets the callback that determines the currently active kernel.
func (s *XrayGRPCService) SetActiveKernelFunc(fn func() string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activeKernelFn = fn
}

// SetAddrResolver задаёт функцию динамического определения адреса Xray gRPC API
// (например из FindXrayAPIFragment). Пустой результат функции использует
// базовый адрес, переданный в NewXrayGRPCService.
func (s *XrayGRPCService) SetAddrResolver(fn func() string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addrResolver = fn
}

// Start starts the service.
func (s *XrayGRPCService) Start() {
	// Ready for on-demand connections
}

// validateLoopbackGRPCAddr проверяет и нормализует адрес Xray gRPC API строго
// в loopback host:port (127.0.0.1 / ::1 / localhost, порт 1..65535), чтобы
// произвольные значения api.listen из конфига не вызывали незашифрованных внешних соединений.
func validateLoopbackGRPCAddr(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "/?#@ \t\r\n") {
		return "", false
	}
	host, portStr, err := net.SplitHostPort(s)
	if err != nil {
		return "", false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", false
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	if !strings.EqualFold(host, "localhost") {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return "", false
		}
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), true
}

// Acquire gets or creates an on-demand gRPC connection and returns an xrayapi.Client
// along with a release function. The caller MUST call release() when finished.
func (s *XrayGRPCService) Acquire(ctx context.Context) (*xrayapi.Client, func(), error) {
	targetAddr, err := s.resolveTargetAddr()
	if err != nil {
		return nil, nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.stopped {
		return nil, nil, ErrServiceStopped
	}
	slot, err := s.acquireSlotLocked(targetAddr)
	if err != nil {
		return nil, nil, err
	}
	return xrayapi.NewClient(slot.conn), s.makeSlotRelease(slot), nil
}

func (s *XrayGRPCService) resolveTargetAddr() (string, error) {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return "", ErrServiceStopped
	}
	kernelFn := s.activeKernelFn
	resolver := s.addrResolver
	targetAddr := s.addr
	s.mu.Unlock()

	if kernelFn != nil {
		if kernel := kernelFn(); kernel != "xray" {
			return "", fmt.Errorf("%w (active: %s)", ErrKernelNotXray, kernel)
		}
	}
	if resolver != nil {
		if resolved, ok := validateLoopbackGRPCAddr(resolver()); ok {
			targetAddr = resolved
		}
	}
	return targetAddr, nil
}

func (s *XrayGRPCService) acquireSlotLocked(targetAddr string) (*grpcConnSlot, error) {
	// Если адрес API изменился относительно текущего соединения, закрываем
	// старое немедленно (когда refs == 0) или переводим в retired до завершения
	// активных RPC.
	if s.slot != nil && s.slot.addr != targetAddr {
		s.stopIdleTimerLocked()
		if s.slot.refs == 0 {
			_ = s.slot.conn.Close()
		} else {
			s.slot.retired = true
		}
		s.slot = nil
	}
	if s.slot == nil {
		conn, err := grpc.NewClient(
			targetAddr,
			grpc.WithTransportCredentials(insecure.NewCredentials()),
		)
		if err != nil {
			return nil, fmt.Errorf("failed to connect to Xray gRPC: %w", err)
		}
		s.slot = &grpcConnSlot{conn: conn, addr: targetAddr}
	}
	s.stopIdleTimerLocked()
	s.slot.refs++
	return s.slot, nil
}

func (s *XrayGRPCService) stopIdleTimerLocked() {
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
}

func (s *XrayGRPCService) makeSlotRelease(slot *grpcConnSlot) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			s.releaseSlot(slot)
		})
	}
}

func (s *XrayGRPCService) releaseSlot(slot *grpcConnSlot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot.refs--
	if slot.refs > 0 {
		return
	}
	slot.refs = 0
	if slot.retired || s.stopped || s.slot != slot {
		_ = slot.conn.Close()
		return
	}
	s.stopIdleTimerLocked()
	s.idleTimer = time.AfterFunc(s.idleDuration, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.slot == slot && slot.refs == 0 && !s.stopped {
			_ = slot.conn.Close()
			s.slot = nil
		}
	})
}

// BalancerTarget читает текущую цель для опроса «Сейчас» страницы «Прокси».
// OverrideBalancerTarget панель не вызывает: выбор остаётся за ядром.
// Пустые цели означают, что текущий узел неизвестен, в том числе без живых узлов.
func (s *XrayGRPCService) BalancerTarget(ctx context.Context, tag string) (target string, known bool, err error) {
	client, release, err := s.Acquire(ctx)
	if err != nil {
		return "", false, err
	}
	defer release()
	info, err := client.BalancerInfo(ctx, tag)
	if err != nil {
		return "", false, err
	}
	if info.Override != "" {
		return info.Override, true, nil
	}
	for _, candidate := range info.Targets {
		if candidate != "" {
			return candidate, true, nil
		}
	}
	return "", false, nil
}

// Stop closes the connection and marks the service stopped.
func (s *XrayGRPCService) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.stopped {
		return
	}
	s.stopped = true

	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}

	if s.slot != nil {
		if s.slot.refs == 0 {
			_ = s.slot.conn.Close()
		} else {
			s.slot.retired = true
		}
		s.slot = nil
	}
}
