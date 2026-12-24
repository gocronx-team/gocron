package utils

import (
	"testing"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
)

func TestChunkDecoder(t *testing.T) {
	gbk, err := simplifiedchinese.GBK.NewEncoder().String("备份ok完成")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, input, want string
		encoding          encoding.Encoding
	}{
		{"ascii", "backup ok\n", "backup ok\n", unicode.UTF8},
		{"utf-8", "备份ok完成 😀", "备份ok完成 😀", unicode.UTF8},
		{"invalid utf-8", "a\xffb", "a\uFFFDb", unicode.UTF8},
		{"gbk", gbk, "备份ok完成", simplifiedchinese.GBK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for size := 1; size <= len(tc.input); size++ {
				d := &chunkDecoder{transformer: tc.encoding.NewDecoder()}
				got := ""
				for rest := tc.input; rest != ""; {
					n := min(size, len(rest))
					got += d.decode([]byte(rest[:n]), false)
					rest = rest[n:]
				}
				got += d.decode(nil, true)
				if got != tc.want {
					t.Fatalf("chunks of %d bytes: got %q, want %q", size, got, tc.want)
				}
			}
		})
	}

	d := &chunkDecoder{transformer: unicode.UTF8.NewDecoder()}
	if got := d.decode([]byte("ok\xe5\xa4"), false) + d.decode(nil, true); got != "ok\uFFFD" {
		t.Fatalf("incomplete character at the end: got %q", got)
	}
}
