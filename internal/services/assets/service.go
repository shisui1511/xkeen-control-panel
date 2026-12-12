package assets

import (
	_ "embed"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

//go:embed default_assets.json
var defaultAssets []byte

type AssetsService struct {
	mu      sync.RWMutex
	dataDir string
}

func NewService(dataDir string) *AssetsService {
	return &AssetsService{
		dataDir: dataDir,
	}
}

// GetDefinition loads assets schema from disk (assets-definition.json in dataDir).
// If missing or syntax error, it falls back to defaultAssets.
// Additionally, it automatically migrates the disk version to ensure all rule-providers
// from the embedded schema are synchronized and up-to-date.
func (s *AssetsService) GetDefinition() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	diskPath := filepath.Join(s.dataDir, "assets-definition.json")
	if _, err := os.Stat(diskPath); err == nil {
		data, err := os.ReadFile(diskPath)
		if err == nil {
			var diskSchema map[string]interface{}
			if err := json.Unmarshal(data, &diskSchema); err == nil {
				latestData := data
				var anyModified bool

				if updated, err := s.migrateRuleProvidersIfNeeded(diskSchema); err == nil && updated != nil {
					latestData = updated
					anyModified = true
					// Re-parse for next migration step
					json.Unmarshal(updated, &diskSchema) //nolint:errcheck
				}
				if updated, err := s.migratePresetsIfNeeded(diskSchema); err == nil && updated != nil {
					latestData = updated
					anyModified = true
				}

				if anyModified {
					if writeErr := utils.AtomicWriteFile(diskPath, latestData, 0600); writeErr == nil {
						return latestData, nil
					}
				}
				return data, nil
			}
			log.Printf("WARNING: assets-definition.json on disk has invalid syntax: %v. Falling back to embedded schema.", err)
		}
	}

	if len(defaultAssets) == 0 {
		return []byte("{}"), nil
	}

	return defaultAssets, nil
}

func (s *AssetsService) migrateRuleProvidersIfNeeded(diskSchema map[string]interface{}) ([]byte, error) {
	var defaultSchema map[string]interface{}
	if err := json.Unmarshal(defaultAssets, &defaultSchema); err != nil {
		return nil, err
	}

	embeddedMihomo, ok := defaultSchema["mihomo"].(map[string]interface{})
	if !ok {
		return nil, nil
	}
	embeddedProviders, ok := embeddedMihomo["rule_providers"].([]interface{})
	if !ok {
		return nil, nil
	}

	diskMihomo, ok := diskSchema["mihomo"].(map[string]interface{})
	if !ok {
		diskMihomo = make(map[string]interface{})
		diskSchema["mihomo"] = diskMihomo
	}
	diskProvidersRaw, ok := diskMihomo["rule_providers"].([]interface{})
	if !ok {
		diskProvidersRaw = []interface{}{}
	}

	embeddedProvidersMap := make(map[string]map[string]interface{})
	for _, p := range embeddedProviders {
		if pMap, ok := p.(map[string]interface{}); ok {
			if name, ok := pMap["name"].(string); ok {
				embeddedProvidersMap[name] = pMap
			}
		}
	}

	var updatedProviders []interface{}
	diskSeen := make(map[string]bool)
	var modified bool

	for _, p := range diskProvidersRaw {
		pMap, ok := p.(map[string]interface{})
		if !ok {
			updatedProviders = append(updatedProviders, p)
			continue
		}
		name, ok := pMap["name"].(string)
		if !ok {
			updatedProviders = append(updatedProviders, p)
			continue
		}

		diskSeen[name] = true
		embMap, exists := embeddedProvidersMap[name]
		if exists {
			if !areProviderFieldsEqual(pMap, embMap) {
				updatedProviders = append(updatedProviders, embMap)
				modified = true
			} else {
				updatedProviders = append(updatedProviders, pMap)
			}
		} else {
			updatedProviders = append(updatedProviders, pMap)
		}
	}

	for name, embMap := range embeddedProvidersMap {
		if !diskSeen[name] {
			updatedProviders = append(updatedProviders, embMap)
			modified = true
		}
	}

	if modified {
		diskMihomo["rule_providers"] = updatedProviders
		diskSchema["mihomo"] = diskMihomo
		updated, err := json.MarshalIndent(diskSchema, "", "  ")
		if err != nil {
			return nil, err
		}
		return updated, nil
	}

	return nil, nil
}

// migratePresetsIfNeeded compares embedded presets (from default_assets.json) against
// the disk version. If any preset in the embedded list differs from the corresponding
// preset on disk (by matching "id"), the disk preset is overwritten with the embedded
// version. New embedded presets are appended. This ensures that changes like adding
// a new proxy group propagate automatically to existing installations.
func (s *AssetsService) migratePresetsIfNeeded(diskSchema map[string]interface{}) ([]byte, error) {
	var defaultSchema map[string]interface{}
	if err := json.Unmarshal(defaultAssets, &defaultSchema); err != nil {
		return nil, err
	}

	embeddedMihomo, ok := defaultSchema["mihomo"].(map[string]interface{})
	if !ok {
		return nil, nil
	}
	embeddedPresets, ok := embeddedMihomo["presets"].([]interface{})
	if !ok {
		return nil, nil
	}

	diskMihomo, ok := diskSchema["mihomo"].(map[string]interface{})
	if !ok {
		diskMihomo = make(map[string]interface{})
		diskSchema["mihomo"] = diskMihomo
	}
	diskPresetsRaw, _ := diskMihomo["presets"].([]interface{})

	// Build a map of embedded presets by id.
	embeddedByID := make(map[string]interface{})
	embeddedOrder := make([]string, 0, len(embeddedPresets))
	for _, p := range embeddedPresets {
		if pMap, ok := p.(map[string]interface{}); ok {
			if id, ok := pMap["id"].(string); ok {
				embeddedByID[id] = pMap
				embeddedOrder = append(embeddedOrder, id)
			}
		}
	}

	// Build a map of disk presets by id for fast lookup.
	diskByID := make(map[string]int) // id → index in diskPresetsRaw
	for i, p := range diskPresetsRaw {
		if pMap, ok := p.(map[string]interface{}); ok {
			if id, ok := pMap["id"].(string); ok {
				diskByID[id] = i
			}
		}
	}

	var modified bool

	// Update or append each embedded preset onto the disk list.
	for _, id := range embeddedOrder {
		embedPreset := embeddedByID[id]
		if idx, exists := diskByID[id]; exists {
			// Overwrite the disk preset with the embedded canonical version.
			embJSON, _ := json.Marshal(embedPreset)
			diskJSON, _ := json.Marshal(diskPresetsRaw[idx])
			if string(embJSON) != string(diskJSON) {
				diskPresetsRaw[idx] = embedPreset
				modified = true
			}
		} else {
			// New preset not present on disk — append it.
			diskPresetsRaw = append(diskPresetsRaw, embedPreset)
			modified = true
		}
	}

	if modified {
		diskMihomo["presets"] = diskPresetsRaw
		diskSchema["mihomo"] = diskMihomo
		updated, err := json.MarshalIndent(diskSchema, "", "  ")
		if err != nil {
			return nil, err
		}
		log.Printf("[AssetsService] migrated presets in assets-definition.json")
		return updated, nil
	}
	return nil, nil
}

func areProviderFieldsEqual(a, b map[string]interface{}) bool {
	keys := []string{"url", "behavior", "format", "outbound"}
	for _, k := range keys {
		aVal, _ := a[k].(string)
		bVal, _ := b[k].(string)
		if aVal != bVal {
			return false
		}
	}

	aPayload, aHas := a["payload"].([]interface{})
	bPayload, bHas := b["payload"].([]interface{})
	if aHas != bHas {
		return false
	}
	if aHas && bHas {
		if len(aPayload) != len(bPayload) {
			return false
		}
		for i := range aPayload {
			aS, _ := aPayload[i].(string)
			bS, _ := bPayload[i].(string)
			if aS != bS {
				return false
			}
		}
	}
	return true
}
