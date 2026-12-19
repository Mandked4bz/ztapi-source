package controller

import (
	"math"
	"os"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/setting/operation_setting"
)

// effectiveDisplayCNYRate is a display-only projection, not a settlement rate.
func effectiveDisplayCNYRate(fallback float64) (float64, bool) {
	if os.Getenv("ZTAPI_CNY_TOPUP_PUBLIC") == "true" {
		if rate, ok := configuredCNYTopUpRate(); ok {
			return rate.InexactFloat64(), true
		}
	}
	return fallback, !math.IsNaN(fallback) && !math.IsInf(fallback, 0) && fallback >= 0.000001 && fallback <= 1000000
}

func publicAlipayDisplayRate() (float64, bool) {
	if os.Getenv("ZTAPI_CNY_TOPUP_PUBLIC") != "true" || os.Getenv("ZTAPI_CNY_TOPUP_ENABLED") != "true" || !operation_setting.IsPaymentComplianceConfirmed() {
		return 0, false
	}
	methods := strings.Split(os.Getenv("ZTAPI_CNY_TOPUP_METHODS"), ",")
	for i, method := range methods {
		if (method != "alipay" && method != "wxpay") || slices.Contains(methods[:i], method) {
			return 0, false
		}
	}
	if !slices.Contains(methods, "alipay") {
		return 0, false
	}
	rate, ok := configuredCNYTopUpRate()
	if !ok {
		return 0, false
	}
	return rate.InexactFloat64(), true
}
