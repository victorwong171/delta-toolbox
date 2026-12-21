package compression

import (
	"strconv"
	"strings"
)

// DefaultPreference 是内容协商的默认优先级：zstd 优先，gzip 兜底。
//
// 之所以不用 brotli 打头：纯 Go 的 brotli 编码器吞吐明显低于 zstd，
// 而 HTTP 场景下 zstd 的压缩率与 brotli 处于同一档位。
var DefaultPreference = []string{"zstd", "gzip"}

// Negotiate 从 Accept-Encoding 头中挑选服务端可用的最优编码。
//
// available 必须按优先级从高到低排列；q 权重相同时保留更靠前的编码。
// 返回空字符串表示应当返回未压缩的原始内容。
func Negotiate(acceptEncoding string, available []string) string {
	if acceptEncoding == "" || len(available) == 0 {
		return ""
	}

	weights := parseAcceptEncoding(acceptEncoding)
	wildcard, hasWildcard := weights["*"]

	best := ""
	bestQ := 0.0
	for _, candidate := range available {
		enc := normalizeEncoding(candidate)
		if enc == "" || enc == "identity" {
			continue
		}

		weight, ok := weights[enc]
		if !ok {
			if !hasWildcard {
				continue
			}
			weight = wildcard
		}
		if weight <= 0 {
			continue
		}
		// 严格大于：权重相同时保留 available 中优先级更高的编码。
		if weight > bestQ {
			best, bestQ = enc, weight
		}
	}

	return best
}

// parseAcceptEncoding 解析 Accept-Encoding，返回 编码 -> q 权重（0~1）。
func parseAcceptEncoding(header string) map[string]float64 {
	weights := make(map[string]float64)

	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		fields := strings.Split(part, ";")
		enc := normalizeEncoding(fields[0])
		if enc == "" {
			continue
		}

		weight := 1.0
		for _, param := range fields[1:] {
			param = strings.TrimSpace(param)
			if len(param) < 2 || (param[0] != 'q' && param[0] != 'Q') || param[1] != '=' {
				continue
			}
			v, err := strconv.ParseFloat(strings.TrimSpace(param[2:]), 64)
			if err != nil || v < 0 || v > 1 {
				// 非法权重按 RFC 9110 视为“不可接受”。
				weight = 0
				continue
			}
			weight = v
		}

		weights[enc] = weight
	}

	return weights
}

// normalizeEncoding 统一编码名的大小写与历史别名。
func normalizeEncoding(enc string) string {
	enc = strings.ToLower(strings.TrimSpace(enc))
	switch enc {
	case "x-gzip":
		return "gzip"
	case "none":
		return "identity"
	default:
		return enc
	}
}
