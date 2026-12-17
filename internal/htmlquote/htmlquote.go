// Package htmlquote holds the one quoting rule every HTML tag scanner in this module shares.
package htmlquote

// OpensValue reports whether the quote character at src[i], met inside a tag but outside any quoted value, starts a
// quoted attribute value. In HTML it does only right after "=" (white space may come between). Any other quote is a
// stray character that a browser ignores, as in `<svg role="img" ">`. A scanner that takes a stray quote for an
// opening one runs past the end of the tag and swallows the page up to the next quote.
func OpensValue(src string, i int) bool {
	for i--; i >= 0; i-- {
		switch src[i] {
		case ' ', '\t', '\n', '\r', '\f':
			continue
		}
		return src[i] == '='
	}
	return false
}
