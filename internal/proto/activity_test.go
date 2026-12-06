package proto

import (
	"reflect"
	"strings"
	"testing"
)

func TestSplitSteps(t *testing.T) {
	got := SplitSteps(" 读契约 ; 写注册表；;  测试 ;")
	if want := []string{"读契约", "写注册表", "测试"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
	many := strings.Repeat("x;", 30)
	if n := len(SplitSteps(many)); n != MaxSteps {
		t.Fatalf("steps not capped: %d", n)
	}
	long := SplitSteps(strings.Repeat("步", 100))
	if n := len([]rune(long[0])); n != MaxStepRunes {
		t.Fatalf("step not cut: %d", n)
	}
}

func TestValidAgent(t *testing.T) {
	for s, ok := range map[string]bool{"w1": true, "hark.sub-2_a": true, "": false, "-x": false, "a b": false, "名": false, strings.Repeat("a", 33): false} {
		if ValidAgent(s) != ok {
			t.Errorf("%q: want %v", s, ok)
		}
	}
}
