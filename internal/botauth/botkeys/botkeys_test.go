package botkeys

import (
	"fmt"
	"strings"
	"testing"
)

func TestValidity(t *testing.T) {
	for _, c := range []struct {
		nbf, exp         string
		wantNbf, wantExp int64
	}{
		{"", "", DefaultNotBefore, 0},
		{" 1800000000 ", "1900000000", 1_800_000_000, 1_900_000_000},
		{"1800000000", "1800000000", 1_800_000_000, 0},
		{"-5", "soon", DefaultNotBefore, 0},
		{"1.5", "1", DefaultNotBefore, 0},
	} {
		if nbf, exp := Validity(c.nbf, c.exp); nbf != c.wantNbf || exp != c.wantExp {
			t.Errorf("%q, %q: got %d, %d", c.nbf, c.exp, nbf, exp)
		}
	}
}

func TestPublicKeys(t *testing.T) {
	x := strings.Repeat("A", 43)
	if got := fmt.Sprint(PublicKeys(" " + x + "= , short, ,not base64!," + x)); got != "["+x+"]" {
		t.Errorf("got %s", got)
	}
	keys := Distinct([]PublicJWK{{Kid: "a", X: "1"}, {Kid: "", X: "2"}, {Kid: "b", X: "3"}, {Kid: "a", X: "4"}})
	if len(keys) != 2 || keys[0].X != "1" || keys[1].X != "3" {
		t.Errorf("got %+v", keys)
	}
	if got := string(Directory{Keys: Distinct(nil)}.JSON()); got != "{\n  \"keys\": []\n}" {
		t.Errorf("no keys: %s", got)
	}
}

func TestDirectorySignature(t *testing.T) {
	params, base := DirectorySignature(" Hub.Example.com ", "kid1", "bm9uY2U=", 1000)
	want := `("@authority";req);created=1000;expires=1300;keyid="kid1";alg="ed25519";nonce="bm9uY2U=";tag="http-message-signatures-directory"`
	if params != want {
		t.Errorf("params: %s", params)
	}
	if base != "\"@authority\";req: hub.example.com\n\"@signature-params\": "+want {
		t.Errorf("base: %s", base)
	}
}
