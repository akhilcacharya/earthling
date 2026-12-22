// Package std holds the standard library, the kernel and the network app, all
// written in Earthling.
package std

import (
	"embed"
	"strings"
	"sync"
)

//go:embed *.earth
var files embed.FS

// Modules is the source of each module by name.
var Modules = sync.OnceValue(func() map[string]string {
	out := map[string]string{}
	entries, err := files.ReadDir(".")
	if err != nil {
		panic(err)
	}
	for _, e := range entries {
		src, err := files.ReadFile(e.Name())
		if err != nil {
			panic(err)
		}
		out[strings.TrimSuffix(e.Name(), ".earth")] = string(src)
	}
	return out
})
