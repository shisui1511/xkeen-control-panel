package sources

import (
	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
)

// Имена ядер для версий и матрицы возможностей.
const (
	kernelXray   = configlayer.KernelXray
	kernelMihomo = configlayer.KernelMihomo
)

// gateFor — ворота функции для установленного ядра: функция доступна, если
// версия её не исключает (неопределённая версия, в том числе alpha, считается
// «доступно», T-144-05). Для неустановленного ядра берётся «последняя известная
// версия», чтобы метки «только <ядро>» были стабильными.
func gateFor(kernel, version string, f configlayer.Feature, installed bool, latest nodes.Gate) nodes.Gate {
	if !installed {
		return latest
	}
	return nodes.Gate{
		OK:  configlayer.FeatureAvailable(kernel, version, f) != configlayer.Unavailable,
		Min: configlayer.FeatureMinVersion(f),
	}
}

// caps считает версионные ворота обоих ядер по установленным версиям.
func (s *Service) caps(installed configlayer.InstalledKernels) nodes.Caps {
	latest := nodes.CapsLatest()
	x, m := installed.Xray, installed.Mihomo
	var xVer, mVer string
	if x {
		xVer = s.d.KernelVersion(kernelXray)
	}
	if m {
		mVer = s.d.KernelVersion(kernelMihomo)
	}
	return nodes.Caps{
		XrayXHTTP:        gateFor(kernelXray, xVer, configlayer.FeatureXrayXHTTP, x, latest.XrayXHTTP),
		XrayFinalmask:    gateFor(kernelXray, xVer, configlayer.FeatureXrayFinalmask, x, latest.XrayFinalmask),
		XrayMKCPLegacy:   gateFor(kernelXray, xVer, configlayer.FeatureXrayMKCPLegacy, x, latest.XrayMKCPLegacy),
		XraySessionID:    gateFor(kernelXray, xVer, configlayer.FeatureXraySessionIDFields, x, latest.XraySessionID),
		MihomoXHTTP:      gateFor(kernelMihomo, mVer, configlayer.FeatureMihomoXHTTP, m, latest.MihomoXHTTP),
		MihomoXHTTPReuse: gateFor(kernelMihomo, mVer, configlayer.FeatureMihomoXHTTPReuse, m, latest.MihomoXHTTPReuse),
		MihomoAWG:        gateFor(kernelMihomo, mVer, configlayer.FeatureMihomoAWG, m, latest.MihomoAWG),
		MihomoAWG15:      gateFor(kernelMihomo, mVer, configlayer.FeatureMihomoAWG15, m, latest.MihomoAWG15),
		MihomoAWG20:      gateFor(kernelMihomo, mVer, configlayer.FeatureMihomoAWG20, m, latest.MihomoAWG20),
		MihomoAWG3:       gateFor(kernelMihomo, mVer, configlayer.FeatureMihomoAWG3, m, latest.MihomoAWG3),
	}
}
