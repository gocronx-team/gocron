package utils

import (
	"unicode/utf8"

	"golang.org/x/text/transform"
)

// chunkDecoder converts command output to valid UTF-8 piece by piece. A read
// from the output pipe can end in the middle of a character; those bytes are
// kept for the next piece. Protobuf refuses strings that are not valid UTF-8,
// so one such piece would end the whole stream with an error.
type chunkDecoder struct {
	transformer transform.Transformer
	pending     []byte
}

// decode returns the text that is complete so far. With final set, it also
// returns what is left, with U+FFFD in place of incomplete characters.
func (d *chunkDecoder) decode(p []byte, final bool) string {
	src := append(d.pending, p...)
	// one source byte becomes at most one character of utf8.UTFMax bytes
	dst := make([]byte, len(src)*utf8.UTFMax)
	nDst, nSrc, _ := d.transformer.Transform(dst, src, final)
	d.pending = append([]byte(nil), src[nSrc:]...)
	return string(dst[:nDst])
}
