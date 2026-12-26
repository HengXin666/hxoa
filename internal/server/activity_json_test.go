package server

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// nilSlices lists every nil slice that encoding/json would write as null:
// fields without omitempty, found anywhere under v. Consumers parse these
// fields as arrays, so null breaks them (HX-AIOA #1739).
func nilSlices(v reflect.Value, path string, out *[]string) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			nilSlices(v.Elem(), path, out)
		}
	case reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			nilSlices(v.Index(i), path+"[]", out)
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			nilSlices(v.MapIndex(k), path+"{}", out)
		}
	case reflect.Struct:
		t := v.Type()
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			tag := f.Tag.Get("json")
			if tag == "-" {
				continue
			}
			name, opts, _ := strings.Cut(tag, ",")
			if name == "" {
				name = f.Name
			}
			fv := v.Field(i)
			if fv.Kind() == reflect.Slice && fv.IsNil() && !strings.Contains(opts, "omitempty") && fv.Type().Elem().Kind() != reflect.Uint8 {
				*out = append(*out, path+"."+name)
				continue
			}
			nilSlices(fv, path+"."+name, out)
		}
	}
}

// Every lane shape the activity endpoint serves encodes its lists as [],
// never null: a fresh lane, a structured plan with every item dropped or
// none declared, a legacy checkpoint plan, a running step with an exec.
func TestActivityJSONHasNoNullLists(t *testing.T) {
	var a activity
	fresh := actWho{Tok: "t0", Label: "fresh"}
	a.op(fresh, t0, "read", "", "a.go", "")

	empty := actWho{Tok: "t1", Label: "empty-plan"}
	a.ckpt(empty, t0, planCkpt(), nil)

	dropped := actWho{Tok: "t2", Label: "dropped"}
	a.ckpt(dropped, t0, planCkpt(pi("a")), nil)
	a.ckpt(dropped, t0.Add(time.Minute), planCkpt(), nil)

	legacy := actWho{Tok: "t3", Label: "legacy"}
	a.ckpt(legacy, t0, Ckpt{Phase: "plan", Decision: "a; b", Steps: []string{"a", "b"}}, nil)

	busy := actWho{Tok: "t4", Label: "busy", Agent: "w"}
	a.ckpt(busy, t0, planCkpt(pi("a", "srv/"), pi("b")), nil)
	a.ckpt(busy, t0.Add(time.Minute), Ckpt{Phase: "step", Decision: "go", Item: "a", Status: "start"}, nil)
	a.op(busy, t0.Add(2*time.Minute), "write", "", "srv/x.go", "")
	a.execStart(busy, t0.Add(3*time.Minute), "go test ./...", "", "")

	snap := a.snapshot(t0.Add(4 * time.Minute))
	if len(snap.Agents) != 5 {
		t.Fatalf("want 5 lanes, got %d", len(snap.Agents))
	}
	var bad []string
	nilSlices(reflect.ValueOf(snap), "activity", &bad)
	if len(bad) > 0 {
		t.Fatalf("lists encoded as null: %v", bad)
	}
}

// The overview rows built from the same lanes keep the same rule.
func TestOverviewJSONHasNoNullLists(t *testing.T) {
	s := &Server{}
	w := actWho{Tok: "t1", Label: "empty-plan"}
	s.activity.ckpt(w, t0, planCkpt(), nil)
	s.activity.op(w, t0.Add(time.Minute), "write", "", "a.go", "")
	rows := s.overviewRows(t0.Add(2 * time.Minute))
	var bad []string
	nilSlices(reflect.ValueOf(Overview{Now: t0, Rows: rows}), "overview", &bad)
	if len(bad) > 0 {
		t.Fatalf("lists encoded as null: %v", bad)
	}
}
