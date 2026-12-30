// Package charset reads pages in the encodings the web used before UTF-8, as browsers do (encoding.spec.whatwg.org).
// Go's standard library has no decoders for them.
package charset

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"
)

//go:generate python3 tables.py
//go:embed tables.gz
var tablesGz []byte

const (
	secondBytes = 0xFE - 0x40 + 1 // second bytes
)

// tables maps the name of an encoding to its characters, in the order tables.py describes.
var tables = sync.OnceValue(func() map[string][]rune {
	zr, err := gzip.NewReader(bytes.NewReader(tablesGz))
	if err != nil {
		panic(err)
	}
	text, err := io.ReadAll(zr)
	if err != nil {
		panic(err)
	}
	m := map[string][]rune{}
	for line := range strings.Lines(string(text)) {
		name, chars, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		m[name] = []rune(chars)
	}
	return m
})

// aliases maps other names pages use to the names in tables.
var aliases = map[string]string{}

func init() {
	for name, others := range map[string]string{
		"windows-1252":   "iso-8859-1 iso_8859-1 iso8859-1 latin1 latin-1 l1 ascii us-ascii cp1252 x-cp1252 ansi",
		"windows-1250":   "cp1250 x-cp1250",
		"windows-1251":   "cp1251 x-cp1251",
		"windows-1253":   "cp1253 x-cp1253",
		"windows-1254":   "cp1254 x-cp1254 iso-8859-9 iso_8859-9 iso8859-9 latin5",
		"windows-1255":   "cp1255 x-cp1255",
		"windows-1256":   "cp1256 x-cp1256",
		"windows-1257":   "cp1257 x-cp1257",
		"windows-1258":   "cp1258 x-cp1258",
		"windows-874":    "tis-620 iso-8859-11 iso8859-11 dos-874",
		"iso-8859-2":     "iso_8859-2 iso8859-2 latin2 l2",
		"iso-8859-3":     "iso_8859-3 iso8859-3 latin3 l3",
		"iso-8859-4":     "iso_8859-4 iso8859-4 latin4 l4",
		"iso-8859-5":     "iso_8859-5 iso8859-5 cyrillic",
		"iso-8859-6":     "iso_8859-6 iso8859-6 arabic",
		"iso-8859-7":     "iso_8859-7 iso8859-7 greek",
		"iso-8859-8":     "iso_8859-8 iso8859-8 iso-8859-8-i hebrew visual",
		"iso-8859-10":    "iso_8859-10 iso8859-10 latin6 l6",
		"iso-8859-13":    "iso_8859-13 iso8859-13",
		"iso-8859-14":    "iso_8859-14 iso8859-14 latin8 l8",
		"iso-8859-15":    "iso_8859-15 iso8859-15 latin9 l9",
		"iso-8859-16":    "iso_8859-16 iso8859-16 latin10 l10",
		"ibm866":         "866 cp866",
		"koi8-r":         "koi koi8 koi8_r",
		"koi8-u":         "koi8-ru",
		"macintosh":      "mac x-mac-roman",
		"x-mac-cyrillic": "x-mac-ukrainian",
		"shift_jis":      "shift-jis sjis x-sjis ms_kanji windows-31j ms932 cp932",
		"gb18030":        "gbk gb2312 gb_2312 gb_2312-80 x-gbk cp936",
		"big5":           "big5-hkscs cn-big5 x-x-big5",
		"euc-kr":         "ks_c_5601-1987 ksc5601 ksc_5601 korean windows-949 cp949",
		"euc-jp":         "x-euc-jp",
	} {
		aliases[name] = name
		for _, other := range strings.Fields(others) {
			aliases[other] = name
		}
	}
}

var (
	reTextual     = regexp.MustCompile(`(?i)^\s*(?:text/|application/(?:[a-z0-9.+-]*(?:xml|json|javascript|ecmascript|yaml)))`)
	reHeaderName  = regexp.MustCompile(`(?i)charset\s*=\s*["']?\s*([a-z0-9._-]+)`)
	reMetaCharset = regexp.MustCompile(`(?i)<meta\b[^>]{0,240}\bcharset\s*=\s*["']?\s*([a-z0-9._-]+)`)
	reXMLEncoding = regexp.MustCompile(`(?i)^\s*<\?xml\b[^>]{0,120}\bencoding\s*=\s*["']([a-z0-9._-]+)`)
)

// Text returns the text of a response body. A body that is UTF-8 already, or not text, comes back unchanged.
func Text(body []byte, contentType string) string {
	if utf8.Valid(body) || !reTextual.MatchString(contentType) || isBinary(body) {
		return string(body)
	}
	name := aliases[declared(body, contentType)]
	if name == "" {
		// Nothing usable is declared, or UTF-8 wrongly. A few broken characters do not make a page something else.
		if good, bad := countUTF8(body); good >= bad {
			return strings.ToValidUTF8(string(body), string(utf8.RuneError))
		}
		name = "windows-1252"
	}
	return decode(body, name)
}

// declared is the encoding the response header names, or else the document itself.
func declared(body []byte, contentType string) string {
	head := body[:min(len(body), 2048)]
	m := reHeaderName.FindStringSubmatch(contentType)
	if m == nil {
		if b := reXMLEncoding.FindSubmatch(head); b != nil {
			m = []string{"", string(b[1])}
		} else if b := reMetaCharset.FindSubmatch(head); b != nil {
			m = []string{"", string(b[1])}
		} else {
			return ""
		}
	}
	return strings.ToLower(m[1])
}

func isBinary(body []byte) bool {
	if bytes.HasPrefix(body, []byte("%PDF-")) {
		return true
	}
	head := body[:min(len(body), 4096)]
	control := 0
	for _, b := range head {
		switch {
		case b == 0:
			return true
		case b < 0x20 && b != '\t' && b != '\n' && b != '\r' && b != '\f', b == 0x7F:
			control++
		}
	}
	return control*50 > len(head)
}

// countUTF8 counts the characters beyond ASCII that are UTF-8, and the bytes that are not.
func countUTF8(body []byte) (good, bad int) {
	for len(body) > 0 {
		r, size := utf8.DecodeRune(body)
		switch {
		case size == 1 && r == utf8.RuneError:
			bad++
		case size > 1:
			good++
		}
		body = body[size:]
	}
	return good, bad
}

func decode(body []byte, name string) string {
	var out strings.Builder
	out.Grow(len(body) + len(body)/4)
	eucJP := name == "euc-jp"
	if eucJP {
		name = "shift_jis"
	}
	table := tables()[name]
	pairs := len(table) > 128
	for i := 0; i < len(body); {
		b := body[i]
		if b < 0x80 {
			out.WriteByte(b)
			i++
			continue
		}
		if !pairs {
			out.WriteRune(table[b-0x80])
			i++
			continue
		}
		var r rune
		var size int
		switch rest := body[i:]; {
		case eucJP:
			r, size = eucJPRune(table, rest)
		case name == "gb18030" && isFourByteGB(rest):
			r, size = fourByteGB(rest), 4
		default:
			r, size = pairRune(table, rest)
		}
		out.WriteRune(r)
		i += size
	}
	return out.String()
}

// pairRune reads the character at the start of b, which begins with a byte over 0x7F, and how many bytes it takes.
func pairRune(table []rune, b []byte) (rune, int) {
	if r := table[b[0]-0x80]; r != utf8.RuneError {
		return r, 1
	}
	if len(b) < 2 {
		return utf8.RuneError, 1
	}
	if b[0] >= 0x81 && b[0] <= 0xFE && b[1] >= 0x40 && b[1] <= 0xFE {
		if r := table[128+int(b[0]-0x81)*secondBytes+int(b[1]-0x40)]; r != utf8.RuneError {
			return r, 2
		}
	}
	if b[1] < 0x80 {
		return utf8.RuneError, 1 // keep the ASCII byte, which may be the "<" of a tag
	}
	return utf8.RuneError, 2
}

// eucJPRune finds the character in the Shift_JIS table: both number the same 94 by 94 grid.
func eucJPRune(table []rune, b []byte) (rune, int) {
	if len(b) < 2 || b[1] < 0xA1 || b[1] == 0xFF {
		return utf8.RuneError, 1
	}
	switch {
	case b[0] == 0x8E && b[1] <= 0xDF:
		return 0xFF61 + rune(b[1]-0xA1), 2 // half-width katakana
	case b[0] == 0x8F:
		return utf8.RuneError, min(3, len(b)) // JIS X 0212, which Shift_JIS does not have
	case b[0] < 0xA1 || b[0] == 0xFF:
		return utf8.RuneError, 1
	}
	index := int(b[0]-0xA1)*94 + int(b[1]-0xA1)
	first, second := index/188, index%188
	if first += 0x81; first > 0x9F {
		first += 0xE0 - 0xA0
	}
	if second += 0x40; second > 0x7E {
		second++
	}
	r, _ := pairRune(table, []byte{byte(first), byte(second)})
	return r, 2
}

func isFourByteGB(b []byte) bool {
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	return len(b) >= 4 && b[0] >= 0x81 && b[0] <= 0xFE && digit(b[1]) && b[2] >= 0x81 && b[2] <= 0xFE && digit(b[3])
}

// fourByteGB reads the characters above U+FFFF, such as emoji; the few rare ones below it are not in the tables.
func fourByteGB(b []byte) rune {
	index := ((int(b[0]-0x81)*10+int(b[1]-'0'))*126+int(b[2]-0x81))*10 + int(b[3]-'0')
	if r := index - 189_000; r >= 0 && r <= 0xFFFFF {
		return 0x10000 + rune(r)
	}
	return utf8.RuneError
}
