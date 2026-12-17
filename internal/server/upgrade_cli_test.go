package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckSum(t *testing.T) {
	f := filepath.Join(t.TempDir(), "hxoad")
	os.WriteFile(f, []byte("hi\n"), 0o644)
	good := "98ea6e4f216f2fb4b69fff9b3a44842c38686ca685f3f55dc48c5d3fb1107be4  hxoad-linux-amd64\n"
	if _, err := checkSum(f, "hxoad-linux-amd64", "aa  hxoa-linux-amd64\n"+good); err != nil {
		t.Fatal(err)
	}
	if _, err := checkSum(f, "hxoad-linux-amd64", "00"+good[2:]); err == nil {
		t.Fatal("a wrong hash passed")
	}
	if _, err := checkSum(f, "hxoad-linux-arm64", good); err == nil {
		t.Fatal("a missing asset passed")
	}
}

func TestInstallBinCopiesSrcToDst(t *testing.T) {
	d := t.TempDir()
	bin, bak := filepath.Join(d, "hxoad"), filepath.Join(d, "hxoad.bak")
	os.WriteFile(bin, []byte("old"), 0o755)
	if err := installBin(bak, bin); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(bak); string(raw) != "old" {
		t.Fatalf("backup holds %q", raw)
	}
}
