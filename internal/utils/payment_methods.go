package utils

import "strings"

// ExtractYipayPaymentType 从易支付配置类型/订单支付方式名中解析出具体渠道（alipay/wxpay/qqpay）。
// 原来在 handlers 与 services/order 各有一份逻辑，统一到这里，避免两边口径不一致。
func ExtractYipayPaymentType(payType string, orderPaymentMethodName string) string {
	if strings.HasPrefix(payType, "yipay_") {
		return strings.TrimPrefix(payType, "yipay_")
	}
	if orderPaymentMethodName != "" {
		if strings.Contains(orderPaymentMethodName, "yipay_wxpay") || strings.Contains(orderPaymentMethodName, "易支付-微信") {
			return "wxpay"
		}
		if strings.Contains(orderPaymentMethodName, "yipay_alipay") || strings.Contains(orderPaymentMethodName, "易支付-支付宝") {
			return "alipay"
		}
		if strings.Contains(orderPaymentMethodName, "yipay_qqpay") || strings.Contains(orderPaymentMethodName, "易支付-QQ") {
			return "qqpay"
		}
		if strings.HasPrefix(orderPaymentMethodName, "yipay_") {
			parts := strings.Split(orderPaymentMethodName, "yipay_")
			for _, part := range parts {
				switch {
				case strings.HasPrefix(part, "wxpay"):
					return "wxpay"
				case strings.HasPrefix(part, "alipay"):
					return "alipay"
				case strings.HasPrefix(part, "qqpay"):
					return "qqpay"
				}
			}
		}
	}
	return "alipay"
}

// ExtractCodepayPaymentType 从码支付配置类型/请求方式中解析具体渠道（alipay/wxpay）。
func ExtractCodepayPaymentType(payType string, reqMethod string) string {
	if reqMethod != "" && strings.HasPrefix(reqMethod, "codepay_") {
		return strings.TrimPrefix(reqMethod, "codepay_")
	}
	if strings.HasPrefix(payType, "codepay_") {
		return strings.TrimPrefix(payType, "codepay_")
	}
	return "alipay"
}
