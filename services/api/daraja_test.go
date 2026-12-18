package main

import "testing"

func TestNormalizeKEPhone(t *testing.T) {
	cases:=map[string]string{
		"+254712345678":"254712345678",
		"0712345678":"254712345678",
		"712345678":"254712345678",
		"254712345678":"254712345678",
	}
	for input,want:=range cases {
		got,err:=normalizeKEPhone(input)
		if err!=nil||got!=want { t.Fatalf("normalizeKEPhone(%q) = %q, %v; want %q",input,got,err,want) }
	}
	for _,input:=range []string{"123","2547123","abc254712345678","254812345678"} {
		if _,err:=normalizeKEPhone(input);err==nil { t.Errorf("normalizeKEPhone(%q) unexpectedly succeeded",input) }
	}
}

func TestCallbackValueString(t *testing.T) {
	if got:=callbackValueString(float64(254712345678));got!="254712345678" { t.Fatalf("phone callback value = %q",got) }
	if got:=callbackValueString(float64(125));got!="125" { t.Fatalf("amount callback value = %q",got) }
}
