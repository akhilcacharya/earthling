package compiler

import (
	"os"
	"testing"
)

func TestDemoAppsAreApps(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"Guestbook", "Notes"} {
		src, err := os.ReadFile("../demo/" + name + ".earth")
		if err != nil {
			t.Fatal(err)
		}
		p, err := Compile(string(src))
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else if p.Stamps["app"] != "app 1" {
			t.Errorf("%s: the stamp is %s", name, p.Stamps["app"])
		}
	}
	p, err := CompileStd("Kernel")
	if err != nil {
		t.Fatal(err)
	}
	if p.Stamps["kernel"] != "kernel 1" {
		t.Errorf("the kernel's stamp is %s", p.Stamps["kernel"])
	}
}
