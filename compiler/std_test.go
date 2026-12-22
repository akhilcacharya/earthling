package compiler

import (
	"testing"

	"github.com/akhilcacharya/earthling/std"
)

// CompileStd compiles one of the modules that come with Earthling.
func TestStdCompiles(t *testing.T) {
	t.Parallel()
	for name := range std.Modules() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := CompileStd(name); err != nil {
				t.Error(err)
			}
		})
	}
}
