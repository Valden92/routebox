package singbox

import (
	"bytes"
	"testing"
)

func newTestClashController(t *testing.T) *ClashController {
	t.Helper()
	c, err := NewClashController(ClashAPIAddr, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestClashEntropyFailureCannotCreateAnonymousController(t *testing.T) {
	c, err := newClashController(ClashAPIAddr, nil, bytes.NewReader(nil))
	if err == nil || c != nil {
		t.Fatal("entropy failure created a controller")
	}
}
