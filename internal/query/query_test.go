package query

import (
	"reflect"
	"testing"
)

func TestNormalizeAndTokenizePreserveIdentifiers(t *testing.T) {
	if got := Normalize("  What   IS the\tSLA? "); got != "what is the sla?" {
		t.Fatalf("normalize = %q", got)
	}
	got := Tokenize("Section 4.2(b) ERR_0x8007; TLS 1.3")
	want := []string{"section", "4.2", "b", "err_0x8007", "tls", "1.3"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tokenize = %v, want %v", got, want)
	}
	got = Tokenize("SOC 2 certification. SAML 2.0. Next")
	want = []string{"soc", "2", "certification", "saml", "2.0", "next"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("trailing-period tokenize = %v, want %v", got, want)
	}
}

func TestContentTokensDropStopwordsAndNormalizePlurals(t *testing.T) {
	got := ContentTokens("What certifications does Acme Cloud hold?")
	want := []string{"certification", "acme", "cloud", "hold"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("content tokens = %v, want %v", got, want)
	}
	got = ContentTokens("Access business regions SLA holds")
	want = []string{"access", "business", "region", "sla", "hold"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalized content tokens = %v, want %v", got, want)
	}
}
