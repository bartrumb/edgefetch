package extract

import (
	"bytes"
	"compress/gzip"
	"io"
	"strings"
)

// MaxGzipTwinTextBytes bounds the text a gzipped twin body may decode to.
const MaxGzipTwinTextBytes = 2 << 20

// DecodeBoundedGzipText gunzips raw and returns at most maxOut bytes of its text (MaxGzipTwinTextBytes when maxOut is
// not positive or larger). raw may be cut short, as an HTTP Range prefix of a large .gz file is: every byte decoded
// before the cut is kept. When the stream was cut or the cap was hit, the last partial line is dropped so a table
// never ends on half a row. ok is false when raw is not gzip or decodes to no text.
//
// Go does this for every hub: the Cloudflare Worker's DecompressionStream returns nothing at all for a cut stream.
func DecodeBoundedGzipText(raw []byte, maxOut int) (string, bool) {
	if len(raw) < 2 || raw[0] != 0x1f || raw[1] != 0x8b {
		return "", false
	}
	if maxOut <= 0 || maxOut > MaxGzipTwinTextBytes {
		maxOut = MaxGzipTwinTextBytes
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return "", false
	}
	out, err := io.ReadAll(io.LimitReader(zr, int64(maxOut)+1))
	cut := err != nil || len(out) > maxOut // io.ErrUnexpectedEOF for a Range prefix
	if len(out) > maxOut {
		out = out[:maxOut]
	}
	if cut {
		if i := bytes.LastIndexByte(out, '\n'); i >= 0 {
			out = out[:i+1]
		}
	}
	text := strings.ToValidUTF8(string(out), "")
	if strings.TrimSpace(text) == "" {
		return "", false
	}
	return text, true
}
