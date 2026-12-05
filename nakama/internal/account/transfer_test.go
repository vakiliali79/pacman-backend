package account

import (
	"bytes"
	"strings"
	"testing"
)

func TestCodes(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 2000; i++ {
		c, err := NewCode()
		if err != nil {
			t.Fatal(err)
		}
		if len(c) != CodeLen+1 || c[CodeLen/2] != '-' {
			t.Fatalf("format %q", c)
		}
		n, err := Normalize(c)
		if err != nil || len(n) != CodeLen {
			t.Fatalf("own code %q does not normalise: %v", c, err)
		}
		if seen[n] {
			t.Fatalf("repeated code after %d", i)
		}
		seen[n] = true
	}
	n1, err := Normalize(" abcde-fghjk ")
	if err != nil || n1 != "ABCDEFGHJK" {
		t.Fatalf("typed input: %q %v", n1, err)
	}
	for _, bad := range []string{"", "ABCDE", "ABCDEFGHJKM", "ABCDE-FGHJ0", "ABCDEFGHJI", "ABCDÉFGHJK"} {
		if _, err := Normalize(bad); err != ErrCode {
			t.Errorf("%q accepted", bad)
		}
	}
	if bytes.Equal(Hash("ABCDEFGHJK"), Hash("ABCDEFGHJM")) || len(Hash("X")) != 32 {
		t.Fatal("hash")
	}
	if strings.ContainsAny(Alphabet, "0O1IL") {
		t.Fatal("look-alike characters in the alphabet")
	}
}
