package dsl

import "testing"

func TestDecodeRecordAmpersand(t *testing.T) {
	for in, want := range map[string]string{
		"Brake &amp; Rotor":            "Brake & Rotor",
		"A &amp; B &amp; C":            "A & B & C",
		"Pesso &amp;amp; Son":          "Pesso & Son",
		"2 &amp;lt; 3":                 "2 &amp;lt; 3",
		"x &amp;amp;lt; y":             "x &amp;amp;lt; y",
		"&amp;#60;b":                   "&amp;#60;b",
		"<p>Brake &amp; Rotor</p>":     "<p>Brake &amp; Rotor</p>",
		"Brake & Rotor":                "Brake & Rotor",
		"Salt &amp; pepper; and spice": "Salt & pepper; and spice",
	} {
		if got := DecodeRecordAmpersand(in); got != want {
			t.Errorf("DecodeRecordAmpersand(%q) = %q, want %q", in, got, want)
		}
	}
}
