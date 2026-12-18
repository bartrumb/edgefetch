package charset

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// The bytes are what Python and browsers write for these words.
func TestTextDecodesDeclaredEncodings(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"shift_jis", "\x89\xbf\x8ai\x82\xcd \x83J\x83^\x83J\x83i\x95\x5c\x8e\xa6 \xca\xdd\xb6\xb8", "価格は カタカナ表示 ﾊﾝｶｸ"},
		{"euc-jp", "\xc6\xfc\xcb\xdc\xb8\xec\xa4\xce\xb2\xc1\xb3\xca \xa5\xab\xa5\xca \x8e\xca\x8e\xdd\x8e\xb6\x8e\xb8", "日本語の価格 カナ ﾊﾝｶｸ"},
		{"gb2312", "\xbc\xdb\xb8\xf1\xa3\xba\xd6\xd0\xce\xc4\xcd\xf8\xd2\xb3", "价格：中文网页"},
		{"gb18030", "\xbc\xdb\xb8\xf1 \x949\xfc6 \xba\xc3", "价格 😀 好"},
		{"big5", "\xc1c\xc5\xe9\xa4\xa4\xa4\xe5\xba\xf4\xad\xb6 \xbb\xf9\xae\xe6", "繁體中文網頁 價格"},
		{"big5-hkscs", "\xca\x5c\x92]\x9d\xf6\xad\xbb\xb4\xe4\x9d\xef", "佢哋喺香港嘅"},
		{"euc-kr", "\xc7\xd1\xb1\xb9\xbe\xee \xc6\xe4\xc0\xcc\xc1\xf6 \xb0\xa1\xb0\xdd \x8cc", "한국어 페이지 가격 똠"},
		{"windows-1251", "\xd6\xe5\xed\xe0 \xf2\xee\xe2\xe0\xf0\xe0 \x97 5 \x88", "Цена товара — 5 €"},
		{"koi8-r", "\xe3\xc5\xce\xc1 \xd4\xcf\xd7\xc1\xd2\xc1", "Цена товара"},
		{"iso-8859-1", "caf\xe9 \x93d\xe9j\xe0 vu\x94 \x80 5", "café “déjà vu” € 5"},
		{"iso-8859-2", "P\xf8\xedli\xb9 \xbelu\xbbou\xe8k\xfd k\xf9\xf2", "Příliš žluťoučký kůň"},
		{"windows-874", "\xc3\xd2\xa4\xd2", "ราคา"},
		{"iso-8859-9", "\xdcr\xfcn fiyat\xfd \xfeu", "Ürün fiyatı şu"},
	} {
		if got := Text([]byte(tc.body), "text/html; charset="+tc.name); got != tc.want {
			t.Errorf("%s by header: %q, want %q", tc.name, got, tc.want)
		}
		meta := `<html><head><meta http-equiv="Content-Type" content="text/html; charset=` + strings.ToUpper(tc.name) + `"></head>`
		if got := Text([]byte(meta+tc.body), "text/html"); got != meta+tc.want {
			t.Errorf("%s by meta tag: %q", tc.name, got)
		}
		xml := `<?xml version="1.0" encoding="` + tc.name + `"?><t>`
		if got := Text([]byte(xml+tc.body+"</t>"), "application/rss+xml"); got != xml+tc.want+"</t>" {
			t.Errorf("%s by XML declaration: %q", tc.name, got)
		}
	}
}

func TestTextWithoutUsableDeclaration(t *testing.T) {
	for _, tc := range []struct{ name, body, contentType, want string }{
		{"UTF-8 stays", "caf\u00e9", "text/html; charset=iso-8859-1", "caf\u00e9"},
		{"Latin-1 without a name", "<p>caf\xe9</p>", "text/html", "<p>caf\u00e9</p>"},
		{"Latin-1 called UTF-8", "<p>caf\xe9</p>", "text/html; charset=utf-8", "<p>caf\u00e9</p>"},
		{"UTF-8 with a broken byte", "caf\u00e9 na\u00efve \xe9", "text/html; charset=utf-8", "caf\u00e9 na\u00efve \ufffd"},
		{"unknown name", "caf\xe9", "text/html; charset=x-made-up", "caf\u00e9"},
		{"a broken pair keeps the tag", "\x83<b>", "text/html; charset=shift_jis", "\ufffd<b>"},
		{"a pair cut at the end", "ok\x83", "text/html; charset=shift_jis", "ok\ufffd"},
		{"not text", "\xff\xd8\xff", "image/jpeg", "\xff\xd8\xff"},
		{"no type", "caf\xe9", "", "caf\xe9"},
		{"a PDF called HTML", "%PDF-1.7 \xe2\xe3", "text/html", "%PDF-1.7 \xe2\xe3"},
		{"binary called text", "a\x00\xff", "text/plain", "a\x00\xff"},
	} {
		if got := Text([]byte(tc.body), tc.contentType); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func FuzzText(f *testing.F) {
	for name := range aliases {
		f.Add([]byte("\x81\x30\x81\x30\x8f\xa1\xfe\xfe"), name)
	}
	f.Fuzz(func(t *testing.T, body []byte, name string) {
		if got := Text(body, "text/html; charset="+name); !utf8.ValidString(got) && !isBinary(body) {
			t.Errorf("%q as %q gives broken text %q", body, name, got)
		}
	})
}
