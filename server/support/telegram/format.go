package telegram

import (
	"html"
	"net/url"
	"regexp"
	"strings"
)

var supportMarkup = regexp.MustCompile("`([^`\r\n]+)`|\\*\\*([^*\r\n]+)\\*\\*|\\[([^\\]\\r\\n]+)\\]\\((https://[^()\\s]+)\\)")

// Render only flat, paired tokens. In particular, code spans and link labels
// are escaped exactly once and do not admit embedded markup.
func renderSupportMarkup(text string) (rich, plain string) {
	var h, p strings.Builder
	last := 0
	for _, m := range supportMarkup.FindAllStringSubmatchIndex(text, -1) {
		h.WriteString(html.EscapeString(text[last:m[0]]))
		p.WriteString(text[last:m[0]])
		raw := text[m[0]:m[1]]
		switch {
		case m[2] >= 0:
			body := text[m[2]:m[3]]
			h.WriteString("<code>" + html.EscapeString(body) + "</code>")
			p.WriteString(body)
		case m[4] >= 0:
			body := text[m[4]:m[5]]
			h.WriteString("<b>" + html.EscapeString(body) + "</b>")
			p.WriteString(body)
		default:
			label, target := text[m[6]:m[7]], text[m[8]:m[9]]
			u, err := url.Parse(target)
			if err != nil || u.Scheme != "https" || u.Host != "ztapi.vip" || u.User != nil || u.Opaque != "" {
				h.WriteString(html.EscapeString(raw))
				p.WriteString(raw)
				break
			}
			h.WriteString(`<a href="` + html.EscapeString(target) + `">` + html.EscapeString(label) + "</a>")
			p.WriteString(label + " (" + target + ")")
		}
		last = m[1]
	}
	h.WriteString(html.EscapeString(text[last:]))
	p.WriteString(text[last:])
	return h.String(), p.String()
}
