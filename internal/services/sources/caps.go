package sources

import (
	"encoding/json"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
)

// Имена ядер для версий и матрицы возможностей.
const (
	kernelXray   = configlayer.KernelXray
	kernelMihomo = configlayer.KernelMihomo
)

// capsCacheKey — ключ кэша версионных ворот: установленность и строковые версии ядер.
type capsCacheKey struct {
	xrayInstalled   bool
	mihomoInstalled bool
	xrayVersion     string
	mihomoVersion   string
}

// caps считает версионные ворота обоих ядер по установленным версиям с кэшированием
// по паре строковых версий и признаков установленности.
func (s *Service) caps(installed configlayer.InstalledKernels) nodes.Caps {
	c, _ := s.capsWithJSON(installed)
	return c
}

// capsWithJSON возвращает версионные ворота и их кэшированное JSON-представление
// для ключа мемоизации каталога. Для неустановленного ядра передаётся пустая
// версия, что соответствует «последней известной версии» (метки «только <ядро>»
// остаются стабильными).
func (s *Service) capsWithJSON(installed configlayer.InstalledKernels) (nodes.Caps, string) {
	x, m := installed.Xray, installed.Mihomo
	var xVer, mVer string
	if x {
		xVer = s.d.KernelVersion(kernelXray)
	}
	if m {
		mVer = s.d.KernelVersion(kernelMihomo)
	}
	key := capsCacheKey{
		xrayInstalled:   x,
		mihomoInstalled: m,
		xrayVersion:     xVer,
		mihomoVersion:   mVer,
	}

	s.capsMu.Lock()
	if s.capsValid && s.capsKey == key {
		c, raw := s.capsVal, s.capsJSON
		s.capsMu.Unlock()
		return c, raw
	}
	s.capsMu.Unlock()

	c := configlayer.NodeCaps(xVer, mVer)
	rawBytes, _ := json.Marshal(c)
	raw := string(rawBytes)

	s.capsMu.Lock()
	s.capsKey = key
	s.capsVal = c
	s.capsJSON = raw
	s.capsValid = true
	s.capsMu.Unlock()
	return c, raw
}
