// Package blocks builds and reads artifact sets (see internal/artifactset). A crawler node uses Cut on the spooled
// download; the Go hub uses Open on what it reads back. Neither holds more than one block of text in memory.
package blocks

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
)

// gzipLevel trades a little size for speed: a node compresses up to 256 MiB while the hub waits.
const gzipLevel = 3

var (
	// ErrBinary means the data is not text.
	ErrBinary = errors.New("not text")
	// ErrTooLarge means the text does not fit one set.
	ErrTooLarge = errors.New("text is over the set limit")
	// ErrMismatch means a stored block is not the one its index describes.
	ErrMismatch = errors.New("block does not match its index")

	errCutShort = errors.New("input ended early")
)

// Emit stores one block: its description, the gzip bytes (the callee keeps them) and the text (only valid during the
// call). Blocks arrive in order.
type Emit func(b artifactset.Block, gz, text []byte) error

// Cut reads text to the end in blocks and returns the index. Bytes that are not valid UTF-8 become U+FFFD, so stored
// text always decodes to the recorded length. A NUL byte means the data is binary.
func Cut(ctx context.Context, r io.Reader, contentType string, maxBytes int, emit Emit) (*artifactset.Index, error) {
	maxBytes = min(maxBytes, artifactset.MaxBytes)
	x := &artifactset.Index{Type: artifactset.Type, V: artifactset.Version, ContentType: artifactset.CleanContentType(contentType)}
	whole := sha256.New()
	in := &validReader{r: r}
	buf := make([]byte, 0, artifactset.MaxBlockBytes)
	zw, err := gzip.NewWriterLevel(io.Discard, gzipLevel)
	if err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := io.ReadFull(in, buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		last := err == io.EOF || err == io.ErrUnexpectedEOF
		if err != nil && !last {
			return nil, err
		}
		if len(buf) == 0 {
			break
		}
		end := len(buf)
		if !last {
			end = cutAt(buf)
		}
		text := buf[:end]
		if bytes.IndexByte(text, 0) >= 0 {
			return nil, ErrBinary
		}
		if x.Bytes+end > maxBytes {
			return nil, ErrTooLarge
		}
		whole.Write(text)
		var gz bytes.Buffer
		zw.Reset(&gz)
		if _, err := zw.Write(text); err != nil {
			return nil, err
		}
		if err := zw.Close(); err != nil {
			return nil, err
		}
		b := artifactset.Block{Blob: shaHex(gz.Bytes()), Content: shaHex(text), Bytes: end}
		b.Chars, b.Lines = artifactset.Measure(text)
		if err := emit(b, gz.Bytes(), text); err != nil {
			return nil, err
		}
		x.Blocks = append(x.Blocks, b)
		x.Bytes, x.Chars, x.Lines = x.Bytes+b.Bytes, x.Chars+b.Chars, x.Lines+b.Lines
		buf = buf[:copy(buf, buf[end:])]
	}
	if len(x.Blocks) == 0 {
		return nil, ErrBinary
	}
	x.SHA256 = hex.EncodeToString(whole.Sum(nil))
	return x, nil
}

// Encode returns the index as a stored object: its gzip bytes and their description. Blob names the set.
func Encode(x *artifactset.Index) (gz []byte, ref artifactset.Block, err error) {
	raw, err := json.Marshal(x)
	if err != nil {
		return nil, ref, err
	}
	if _, err = artifactset.Parse(raw); err != nil {
		return nil, ref, err
	}
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	if _, err = zw.Write(raw); err != nil {
		return nil, ref, err
	}
	if err = zw.Close(); err != nil {
		return nil, ref, err
	}
	return out.Bytes(), artifactset.Block{Blob: shaHex(out.Bytes()), Content: shaHex(raw), Bytes: len(raw)}, nil
}

// OpenIndex unpacks and checks a stored index. The caller has checked that gz hashes to the set's ID.
func OpenIndex(gz []byte) (*artifactset.Index, error) {
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(zr, artifactset.MaxIndexBytes+1))
	if err != nil {
		return nil, err
	}
	return artifactset.Parse(raw)
}

// Open unpacks a stored block and checks it against its index entry.
func Open(b artifactset.Block, gz []byte) ([]byte, error) {
	text, err := unpack(b, gz)
	if err != nil {
		return nil, err
	}
	if chars, _ := artifactset.Measure(text); chars != b.Chars {
		return nil, ErrMismatch
	}
	return text, nil
}

// Check verifies an uploaded block before its index is known: the blob hash, the content hash and the size.
func Check(b artifactset.Block, gz []byte) error {
	if shaHex(gz) != b.Blob {
		return ErrMismatch
	}
	_, err := unpack(b, gz)
	return err
}

func unpack(b artifactset.Block, gz []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, ErrMismatch
	}
	if b.Bytes < 0 || b.Bytes > artifactset.MaxBlockBytes {
		return nil, ErrMismatch
	}
	text := make([]byte, b.Bytes+1)
	n, err := io.ReadFull(zr, text)
	if err != io.ErrUnexpectedEOF || n != b.Bytes {
		return nil, ErrMismatch
	}
	text = text[:n]
	if shaHex(text) != b.Content {
		return nil, ErrMismatch
	}
	return text, nil
}

// cutAt picks the end of a full block: after the last newline near the end, or else between two characters.
func cutAt(b []byte) int {
	if i := bytes.LastIndexByte(b[len(b)-artifactset.MaxCutBack:], '\n'); i >= 0 {
		return len(b) - artifactset.MaxCutBack + i + 1
	}
	end := len(b)
	for i := end - 1; i >= end-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if utf8.FullRune(b[i:]) {
				return end
			}
			return i
		}
	}
	return end
}

func shaHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// validReader passes UTF-8 through and replaces every other byte with U+FFFD.
type validReader struct {
	r    io.Reader
	in   [32 << 10]byte
	n    int // bytes of in not consumed yet
	out  []byte
	from int
	err  error
}

func (v *validReader) Read(p []byte) (int, error) {
	for v.from == len(v.out) {
		if v.err != nil && v.n == 0 {
			return 0, v.err
		}
		if v.err == nil {
			var m int
			m, v.err = v.r.Read(v.in[v.n:])
			v.n += m
			if v.err == io.ErrUnexpectedEOF {
				v.err = errCutShort // ReadFull uses the same value for a normal short last block
			}
		}
		v.out, v.from = v.out[:0], 0
		b := v.in[:v.n]
		if utf8.Valid(b) {
			v.out, b = append(v.out, b...), nil
		}
		for len(b) > 0 {
			if b[0] < utf8.RuneSelf {
				v.out, b = append(v.out, b[0]), b[1:]
				continue
			}
			if v.err == nil && !utf8.FullRune(b) {
				break
			}
			c, w := utf8.DecodeRune(b)
			v.out, b = utf8.AppendRune(v.out, c), b[w:]
		}
		v.n = copy(v.in[:], b)
	}
	n := copy(p, v.out[v.from:])
	v.from += n
	return n, nil
}
