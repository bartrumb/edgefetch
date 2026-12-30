package dsl

import (
	"bufio"
	"errors"
	"io"
)

// ErrJSONStreamTooLarge means the cropped document still exceeds the caller's output cap.
var ErrJSONStreamTooLarge = errors.New("json stream: cropped document over the size cap")

var errJSONStreamMalformed = errors.New("json stream: unbalanced, truncated or too deeply nested document")

// CapJSONArraysStream copies one JSON document from r to w in constant memory, dropping whitespace between tokens and
// every array element past MaxCollectionItems. decodeBoundedJSON crops arrays the same way before decoding, so a dslV2
// spec reads the same values from the cropped copy as from the full document. It writes at most maxOut bytes.
func CapJSONArraysStream(w io.Writer, r io.Reader, maxOut int) error {
	br := bufio.NewReaderSize(r, 64<<10)
	bw := bufio.NewWriterSize(w, 64<<10)
	if bom, err := br.Peek(3); err == nil && string(bom) == "\ufeff" {
		_, _ = br.Discard(3)
	}
	var isObj [MaxJSONDepth + 1]bool
	var commas [MaxJSONDepth + 1]int
	depth, skipDepth, written := 0, 0, 0
	inStr, esc, started := false, false, false
	for {
		ch, err := br.ReadByte()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		emit := skipDepth == 0
		isTopWS := !inStr && (ch == ' ' || ch == '\n' || ch == '\r' || ch == '\t')
		switch {
		case inStr:
			switch {
			case esc:
				esc = false
			case ch == '\\':
				esc = true
			case ch == '"':
				inStr = false
			}
		case isTopWS:
			// A space between two top-level values must not fuse them into one valid token ("1 2").
			emit = emit && depth == 0 && started
		case ch == '"':
			inStr = true
		case ch == '{' || ch == '[':
			depth++
			if depth > MaxJSONDepth {
				return errJSONStreamMalformed
			}
			isObj[depth], commas[depth] = ch == '{', 0
		case ch == '}' || ch == ']':
			if depth == 0 || isObj[depth] != (ch == '}') {
				return errJSONStreamMalformed
			}
			if skipDepth == depth {
				skipDepth, emit = 0, true
			}
			depth--
		case ch == ',' && depth > 0 && !isObj[depth] && skipDepth == 0:
			commas[depth]++
			if commas[depth] == MaxCollectionItems {
				skipDepth, emit = depth, false
			}
		}
		if !isTopWS {
			started = true
		}
		if !emit {
			continue
		}
		written++
		if written > maxOut {
			return ErrJSONStreamTooLarge
		}
		if err := bw.WriteByte(ch); err != nil {
			return err
		}
	}
	if inStr || depth != 0 || !started {
		return errJSONStreamMalformed
	}
	return bw.Flush()
}
