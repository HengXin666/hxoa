package main

import (
	"errors"
	"reflect"
	"testing"
)

func TestGlobals(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		env   string
		rest  []string
		home  bool
		agent string
	}{
		{"none", []string{"cat", "a"}, "", []string{"cat", "a"}, false, ""},
		{"env only", []string{"cat", "a"}, "w2", []string{"cat", "a"}, false, "w2"},
		{"flag wins over env", []string{"--as", "w1", "cat", "a"}, "w2", []string{"cat", "a"}, false, "w1"},
		{"flag with =", []string{"--as=w1", "cat"}, "", []string{"cat"}, false, "w1"},
		{"with -H either order", []string{"--as", "w1", "-H", "exec", "ls"}, "", []string{"exec", "ls"}, true, "w1"},
		{"-H first", []string{"-H", "--as", "w1", "exec"}, "", []string{"exec"}, true, "w1"},
		{"later --as belongs to the command", []string{"exec", "--as", "x"}, "", []string{"exec", "--as", "x"}, false, ""},
	}
	for _, c := range cases {
		rest, home, agent, err := globals(c.args, c.env)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !reflect.DeepEqual(rest, c.rest) || home != c.home || agent != c.agent {
			t.Errorf("%s: got %v %v %q", c.name, rest, home, agent)
		}
	}
}

func TestGlobalsRejectsBadName(t *testing.T) {
	for _, c := range []struct {
		args []string
		env  string
	}{
		{[]string{"--as", "-bad", "cat"}, ""},
		{[]string{"--as", "has space", "cat"}, ""},
		{[]string{"cat"}, "名字"},
		{[]string{"--as"}, ""},
	} {
		_, _, _, err := globals(c.args, c.env)
		var ee *exitErr
		if !errors.As(err, &ee) || ee.code != 2 {
			t.Errorf("%v env=%q: want usage error, got %v", c.args, c.env, err)
		}
	}
}
