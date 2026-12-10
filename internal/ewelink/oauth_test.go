package ewelink

import "testing"

func TestOAuthSign(t *testing.T) {
	// eWeLink's published example: HMAC-SHA256("abc", "ABC_123").
	got := signBody("abc", []byte("ABC_123"))
	const want = "v1+mfNY2ukxswM8sZOTg99srZsVnUVv9DGXeav1096M="
	if got != want {
		t.Fatalf("got %s", got)
	}
}
