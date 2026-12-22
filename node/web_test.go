package node

import (
	"net/http"
	"strings"
	"testing"
)

// Strangers can send any request, and the kernel reads all of it.
func TestLongAddress(t *testing.T) {
	n := start(t, stopped(t))
	defer stop(t, n)
	for _, c := range []struct{ length, status int }{{100, 404}, {maxAddress, 414}, {maxHeaders + 10_000, 431}} {
		resp, err := http.Get("http://" + n.web.listener.Addr().String() + "/apps/potluck/" + strings.Repeat("a", c.length))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != c.status {
			t.Errorf("an address of %d letters got %d, not %d", c.length, resp.StatusCode, c.status)
		}
	}
}
