package bridgeapi

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/shopspring/decimal"
	_ "golang.org/x/image/webp"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"regexp"
)

var keyLike = regexp.MustCompile(`(?i)(?:\bsk-[a-z0-9_-]{3,}|\bbearer\s+\S+|\bbind_[a-z0-9_-]{16,})`)

func Credential(s string) bool { return keyLike.MatchString(s) }
func Amount(q int64) string    { return decimal.NewFromInt(q).Div(decimal.NewFromInt(500000)).String() }
func Dual(s string) string {
	p, e := decimal.NewFromString(s)
	if e != nil {
		return "—"
	}
	return p.String() + " U / ¥" + p.Mul(decimal.NewFromInt(7)).String()
}
func Pair(i, o string) string {
	return "输入 " + Dual(i) + "，输出 " + Dual(o) + " / 百万 Token"
}
func CheckPicture(buf []byte, size string, studio bool) (string, error) {
	bad := errors.New("unsupported image")
	mime := http.DetectContentType(buf)
	if mime != "image/png" && mime != "image/jpeg" && (studio || mime != "image/webp") {
		return "", bad
	}
	cfg, _, e := image.DecodeConfig(bytes.NewReader(buf))
	if e != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 4096 || cfg.Height > 4096 || cfg.Width*cfg.Height > 16000000 || size != "" && size != fmt.Sprintf("%dx%d", cfg.Width, cfg.Height) {
		return "", bad
	}
	if _, _, e = image.Decode(bytes.NewReader(buf)); e != nil {
		return "", bad
	}
	return mime, nil
}
