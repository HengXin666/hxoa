package server

import (
	"encoding/base64"
	"path"
	"regexp"
	"strings"
)

// Command lines nested in an exec, and the files a command line writes, so
// a change made through the shell counts as a pstack build step.

// script is one command line to scan: the exec itself, its stdin, or one
// nested in it. Remote ones run on another machine through ssh, so their
// paths mean nothing here and only their checks, commits and pushes count.
type script struct {
	Text   string
	Dir    string // cd in effect where it was found
	Remote bool
	Python bool
}

var shellNames = map[string]bool{"bash": true, "sh": true, "zsh": true, "dash": true}

// sshArgOpts are the ssh options that take a value.
var sshArgOpts = map[string]bool{"-o": true, "-i": true, "-p": true, "-l": true, "-F": true, "-J": true, "-L": true, "-R": true, "-D": true, "-E": true, "-b": true, "-c": true, "-e": true, "-m": true, "-O": true, "-Q": true, "-S": true, "-W": true, "-w": true}

// scriptsOf lists cmd, the stdin it feeds an interpreter, and every command
// line nested in them (bash -c, ssh host '...', echo <base64> | base64 -d | bash).
// stdin fed to anything else (cat > f, gh --body-file -) is data, not scanned.
func scriptsOf(cmd, stdin string) []script {
	out := []script{{Text: cmd}}
	if stdin != "" {
		w := []string{}
		if segs := shellSegments(cmd); len(segs) > 0 {
			w = command(segs[len(segs)-1])
		}
		switch stdinRunner(w) {
		case "python":
			out = append(out, script{Text: stdin, Python: true})
		case "shell":
			out = append(out, script{Text: stdin})
		}
	}
	for i := 0; i < len(out) && i < 32; i++ {
		if !out[i].Python {
			out = append(out, nested(out[i])...)
		}
	}
	return out
}

func nested(s script) []script {
	var out []script
	segs := shellSegments(s.Text)
	dir := s.Dir
	for i, seg := range segs {
		w := command(seg)
		if len(w) == 0 {
			continue
		}
		name := path.Base(w[0])
		switch {
		case name == "cd" || name == "pushd":
			if len(w) > 1 {
				dir = joinDir(dir, w[1])
			}
		case shellNames[name]:
			for j := 1; j+1 < len(w); j++ {
				if strings.HasPrefix(w[j], "-") && strings.HasSuffix(w[j], "c") {
					out = append(out, script{Text: w[j+1], Dir: dir, Remote: s.Remote})
					break
				}
			}
		case strings.HasPrefix(name, "python"):
			for j := 1; j+1 < len(w); j++ {
				if w[j] == "-c" {
					out = append(out, script{Text: w[j+1], Dir: dir, Remote: s.Remote, Python: true})
					break
				}
			}
		case name == "ssh":
			j := 1
			for j < len(w) && strings.HasPrefix(w[j], "-") {
				if sshArgOpts[w[j]] {
					j++
				}
				j++
			}
			if j+1 < len(w) {
				out = append(out, script{Text: strings.Join(w[j+1:], " "), Remote: true})
			}
		case (name == "echo" || name == "printf") && len(w) == 2 && i+2 < len(segs):
			dec, d2 := command(segs[i+1]), command(segs[i+2])
			if len(dec) >= 2 && path.Base(dec[0]) == "base64" && (dec[1] == "-d" || dec[1] == "--decode") && len(d2) > 0 && shellNames[path.Base(d2[0])] {
				if b, err := base64.StdEncoding.DecodeString(w[1]); err == nil {
					out = append(out, script{Text: string(b), Dir: dir, Remote: s.Remote})
				}
			}
		}
	}
	return out
}

// redirMark prefixes a word that follows > or >> in shellSegments.
const redirMark = "\x00>"

var pyWrite = regexp.MustCompile(`open\(\s*['"]([^'"]+)['"]\s*,\s*['"][wax]|Path\(\s*['"]([^'"]+)['"]\s*\)\.write_(text|bytes)`)
var pyAnyWrite = regexp.MustCompile(`open\([^)]*['"][wax]b?['"]|\.write_(text|bytes)\(|shutil\.(copy|move|rmtree)|os\.(remove|rename|replace)\(`)

// shellWrites lists the files a local command line writes (redirects, sed -i,
// tee, cp, mv, rm, touch, perl -i) and whether it also changes files it does
// not name (git apply, patch, a python write to a computed path).
func shellWrites(s script) (files []shellRead, unnamed bool) {
	if s.Python {
		for _, m := range pyWrite.FindAllStringSubmatch(s.Text, -1) {
			p := m[1]
			if p == "" {
				p = m[2]
			}
			files = append(files, shellRead{Dir: s.Dir, Path: p})
		}
		return files, len(files) == 0 && pyAnyWrite.MatchString(s.Text)
	}
	dir := s.Dir
	for _, seg := range shellSegments(s.Text) {
		for _, a := range seg {
			if strings.HasPrefix(a, redirMark) {
				files = append(files, shellRead{Dir: dir, Path: a[len(redirMark):]})
			}
		}
		w := command(seg)
		if len(w) == 0 {
			continue
		}
		var args []string
		for _, a := range w[1:] {
			if !strings.HasPrefix(a, redirMark) {
				args = append(args, a)
			}
		}
		plain := func(skipFirst bool) []string {
			var out []string
			first := true
			for _, a := range args {
				if strings.HasPrefix(a, "-") {
					continue
				}
				if first && skipFirst {
					first = false
					continue
				}
				out = append(out, a)
			}
			return out
		}
		add := func(ps []string) {
			for _, p := range ps {
				files = append(files, shellRead{Dir: dir, Path: p})
			}
		}
		switch name := path.Base(w[0]); name {
		case "cd", "pushd":
			if len(w) > 1 {
				dir = joinDir(dir, w[1])
			}
		case "sed", "perl":
			inPlace, script := false, false
			for _, a := range args {
				if strings.HasPrefix(a, "-i") || (name == "perl" && strings.HasPrefix(a, "-") && strings.Contains(a, "i")) {
					inPlace = true
				}
				if a == "-e" || (name == "perl" && strings.HasPrefix(a, "-") && strings.HasSuffix(a, "e")) {
					script = true
				}
			}
			if inPlace {
				if script {
					// -e takes the next word; the rest are files
					ps, skip := []string{}, false
					for _, a := range args {
						switch {
						case skip:
							skip = false
						case a == "-e" || (strings.HasPrefix(a, "-") && strings.HasSuffix(a, "e")):
							skip = true
						case !strings.HasPrefix(a, "-"):
							ps = append(ps, a)
						}
					}
					add(ps)
				} else {
					add(plain(true))
				}
			}
		case "tee", "rm", "touch", "truncate":
			add(plain(false))
		case "cp", "mv", "install", "rsync":
			if ps := plain(false); len(ps) >= 2 {
				add(ps[len(ps)-1:])
				if name == "mv" {
					add(ps[:len(ps)-1])
				}
			}
		case "git":
			if len(args) > 0 && (args[0] == "apply" || args[0] == "am") {
				unnamed = true
			}
		case "patch":
			unnamed = true
		}
	}
	return files, unnamed
}

// scratchPath is a path no repository holds: temp files and devices.
func scratchPath(p string) bool {
	for _, pre := range []string{"/tmp/", "/dev/", "/proc/", "/var/tmp/"} {
		if strings.HasPrefix(p, pre) {
			return true
		}
	}
	return false
}

// stdinRunner says whether the command w runs its stdin as a program: a
// shell or python with no -c and no script file, or ssh with no command.
func stdinRunner(w []string) string {
	if len(w) == 0 {
		return ""
	}
	name, args := path.Base(w[0]), w[1:]
	plain := func() bool {
		for _, a := range args {
			switch {
			case a == "-" || a == "-s":
				return true
			case strings.HasPrefix(a, redirMark):
			case strings.HasPrefix(a, "--"):
			case strings.HasPrefix(a, "-"):
				if strings.ContainsRune(a, 'c') {
					return false
				}
			default:
				return false
			}
		}
		return true
	}
	switch {
	case shellNames[name] && plain():
		return "shell"
	case strings.HasPrefix(name, "python") && plain():
		return "python"
	case name == "ssh":
		j := 0
		for j < len(args) && strings.HasPrefix(args[j], "-") {
			if sshArgOpts[args[j]] {
				j++
			}
			j++
		}
		if j+1 >= len(args) {
			return "shell"
		}
	}
	return ""
}
