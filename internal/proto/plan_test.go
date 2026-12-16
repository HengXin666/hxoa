package proto

import "testing"

func TestParsePlan(t *testing.T) {
	p, err := ParsePlan("issue: #45\narch: lanes keep a plan\narch: items carry stats\n# a comment\nsrv | 服务端 | 写 lanePlan | internal/server/, cmd/hxoa/ckpt.go | go test ./...\nui | 面板 | 详情页 | - | npm run build\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.Issue != "#45" || p.Arch != "lanes keep a plan\nitems carry stats" || len(p.Items) != 2 || len(p.Items[0].Files) != 2 || p.Items[1].Files != nil {
		t.Fatalf("%+v", p)
	}
	for _, bad := range []string{
		"arch: x\na | b | c | d | e",               // no issue
		"issue: #1\na | b | c | d | e",             // no arch
		"issue: #1\narch: x\na | b | | d | e",      // no how
		"issue: #1\narch: x\na | b | c | d",        // four fields
		"issue: #1\narch: x\na|b|c|d|e\na|b|c|d|e", // duplicate id
	} {
		if _, err := ParsePlan(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, err := ParsePlan(`{"issue":"o/r#3","arch":"x","items":[{"id":"a","title":"t","how":"h","check":"c"}]}`); err != nil {
		t.Fatal(err)
	}
}
