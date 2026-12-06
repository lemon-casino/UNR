// Package networkmsg 通过上游词条与 CodedError 接口传递网络提示。
package networkmsg

import (
	"errors"
	"strings"

	"github.com/lemon-casino/UNR/internal/i18n"
)

func params(values []any) i18n.Vars {
	vars := i18n.Vars{}
	for i := 0; i+1 < len(values); i += 2 {
		if name, ok := values[i].(string); ok {
			vars[name] = values[i+1]
		}
	}
	return vars
}

// Error 在无界面语言的底层保留词条和参数，由调用边界按当前语言渲染。
func Error(key string, cause error, values ...any) *i18n.CodedError {
	return i18n.NewCodedError(i18n.EnUS, "E_NETWORK_"+strings.ToUpper(key), "network.err."+key, params(values), cause)
}

func Text(loc i18n.Locale, key string, values ...any) string {
	if !strings.HasPrefix(key, "network.") {
		key = "network." + key
	}
	return i18n.M(loc, key, params(values))
}

// Localize 不修改共享错误或全局语言，保留原始错误链与脱敏诊断。
func Localize(err error, loc i18n.Locale) error {
	if err == nil {
		return nil
	}
	var coded *i18n.CodedError
	if errors.As(err, &coded) {
		translated := i18n.NewCodedError(loc, coded.Code, coded.Key, coded.Params, err)
		if err == coded {
			translated.WithDetail(coded.RawDetail)
		}
		return translated
	}
	translated := Error("operation_failed", err)
	translated.Locale = loc
	return translated
}

func Summary(err error, loc i18n.Locale) string {
	if err == nil {
		return ""
	}
	var coded *i18n.CodedError
	if errors.As(Localize(err, loc), &coded) {
		return coded.Summary(loc)
	}
	return ""
}
