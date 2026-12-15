// Package compose builds the only commands Optimus ever sends to a Docker
// host over SSH. Every token is validated or quoted here; no other code path
// may construct a remote command string.
package compose

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// DefaultRootName is the directory created in the SSH user's home when a host
// has no explicit compose root.
const DefaultRootName = "optimus-compose"

// MaxRootLen bounds a compose root; it matches docker_hosts.compose_root.
const MaxRootLen = 512

var (
	projectRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	relPathRe = regexp.MustCompile(`^[A-Za-z0-9._@+-]+(/[A-Za-z0-9._@+-]+)*$`)
	absDirRe  = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)
)

// ValidProject reports whether s is a safe Compose project name.
func ValidProject(s string) bool { return len(s) <= 63 && projectRe.MatchString(s) }

// ValidRelPath reports whether s is a safe relative path with no dot
// segments and no segment that could be read as an option.
func ValidRelPath(s string) bool {
	if !relPathRe.MatchString(s) {
		return false
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == "." || seg == ".." || strings.HasPrefix(seg, "-") {
			return false
		}
	}
	return true
}

// ValidAbsDir reports whether s is a safe absolute directory path.
func ValidAbsDir(s string) bool {
	return absDirRe.MatchString(s) && !strings.Contains(s, "..") && path.Clean(s) == s && s != "/"
}

// ValidRoot reports whether s is an acceptable compose root for a host.
func ValidRoot(s string) bool { return len(s) <= MaxRootLen && ValidAbsDir(s) }

// RootFromHome derives the default compose root from the output of HomeDir.
// It reports false when the home directory is not a safe absolute path.
func RootFromHome(stdout []byte) (string, bool) {
	home := strings.TrimRight(string(stdout), "\r\n")
	if home == "/" || !ValidAbsDir(home) {
		return "", false
	}
	root := path.Join(home, DefaultRootName)
	return root, ValidRoot(root)
}

// ManagedDir is the host directory that holds a project's files.
// It panics unless root and project are valid, so the result is always
// exactly one level below root.
func ManagedDir(root, project string) string {
	mustLayout(root, project)
	return path.Join(root, project)
}

func mustLayout(root, project string) {
	if !ValidProject(project) || !ValidAbsDir(root) {
		panic("compose: invalid root or project")
	}
}

// mustStaging panics unless staging is <root>/.staging/<name> and differs
// from dir, so the recursive delete can only ever remove a staging directory.
func mustStaging(staging, dir string) {
	mustAbs("staging directory", staging)
	if path.Base(path.Dir(staging)) != ".staging" || staging == dir {
		panic("compose: invalid staging directory")
	}
}

// StagingDir is the per-deployment upload directory.
func StagingDir(root, project string, depID uint64) string {
	mustLayout(root, project)
	return path.Join(root, ".staging", project+"-"+strconv.FormatUint(depID, 10))
}

// Target identifies a project on a host.
type Target struct{ Project, Dir, Socket string }

type token struct {
	s      string
	quoted bool
}

// Command is an immutable, validated remote command.
type Command struct {
	env  []string // KEY=value, value is always quoted when rendered
	toks []token
}

func lit(s ...string) []token {
	t := make([]token, len(s))
	for i, v := range s {
		t[i] = token{s: v}
	}
	return t
}

func q(s string) token { return token{s: s, quoted: true} }

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// String renders the command for the remote shell.
func (c Command) String() string {
	parts := make([]string, 0, len(c.env)+len(c.toks))
	for _, e := range c.env {
		k, v, _ := strings.Cut(e, "=")
		parts = append(parts, k+"="+shellQuote(v))
	}
	for _, t := range c.toks {
		if t.quoted {
			parts = append(parts, shellQuote(t.s))
		} else {
			parts = append(parts, t.s)
		}
	}
	return strings.Join(parts, " ")
}

func mustAbs(what, v string) {
	if !ValidAbsDir(v) {
		panic(fmt.Sprintf("compose: invalid %s", what))
	}
}

func mustTarget(t Target) {
	if !ValidProject(t.Project) {
		panic("compose: invalid project")
	}
	mustAbs("directory", t.Dir)
	mustAbs("socket", t.Socket)
}

func dockerEnv(socket string) []string { return []string{"DOCKER_HOST=unix://" + socket} }

func composeCmd(t Target, sub ...string) Command {
	mustTarget(t)
	toks := lit("docker", "compose", "-p")
	toks = append(toks, q(t.Project), token{s: "--project-directory"}, q(t.Dir))
	toks = append(toks, lit(sub...)...)
	return Command{env: dockerEnv(t.Socket), toks: toks}
}

// HomeDir prints the SSH user's home directory. "$HOME" is a fixed literal
// expanded by the remote shell; no caller-supplied token reaches it.
func HomeDir() Command { return Command{toks: lit("printf", `'%s\n'`, `"$HOME"`)} }

// PrepareRoot creates the compose root when missing and fails unless the SSH
// user can write to it.
func PrepareRoot(root string) Command {
	if !ValidRoot(root) {
		panic("compose: invalid compose root")
	}
	toks := lit("mkdir", "-p", "--")
	toks = append(toks, q(root))
	toks = append(toks, lit("&&", "test", "-w")...)
	toks = append(toks, q(root))
	return Command{toks: toks}
}

// Version reports the Compose plugin version.
func Version(socket string) Command {
	mustAbs("socket", socket)
	return Command{env: dockerEnv(socket), toks: lit("docker", "compose", "version", "--short")}
}

// Config renders the resolved project as JSON.
func Config(t Target) Command { return composeCmd(t, "config", "--format", "json") }

// Pull pulls the project's images.
func Pull(t Target) Command { return composeCmd(t, "pull") }

// Up starts the project detached and removes orphans.
func Up(t Target) Command { return composeCmd(t, "up", "-d", "--remove-orphans") }

// Down stops the project; volumes are removed only when requested.
func Down(t Target, removeVolumes bool) Command {
	if removeVolumes {
		return composeCmd(t, "down", "-v")
	}
	return composeCmd(t, "down")
}

// Extract unpacks a tar stream from stdin into the staging directory.
func Extract(stagingDir string) Command {
	mustStaging(stagingDir, "")
	toks := lit("mkdir", "-p", "--")
	toks = append(toks, q(stagingDir))
	toks = append(toks, lit("&&", "tar", "-x", "-f", "-", "-C")...)
	toks = append(toks, q(stagingDir))
	return Command{toks: toks}
}

func joinRel(dir string, files []string) []token {
	out := make([]token, 0, len(files))
	for _, f := range files {
		if !ValidRelPath(f) {
			panic("compose: invalid relative path")
		}
		out = append(out, q(dir+"/"+f))
	}
	return out
}

// Replace removes the listed files, copies the staged tree over the managed
// directory and deletes only the staging directory.
func Replace(staging, dir string, remove []string) Command {
	mustAbs("directory", dir)
	mustStaging(staging, dir)
	toks := lit("mkdir", "-p", "--")
	toks = append(toks, q(dir))
	if len(remove) > 0 {
		toks = append(toks, lit("&&", "rm", "-f", "--")...)
		toks = append(toks, joinRel(dir, remove)...)
	}
	toks = append(toks, lit("&&", "cp", "-Rp", "--")...)
	toks = append(toks, q(staging+"/."), q(dir+"/"))
	toks = append(toks, lit("&&", "rm", "-rf", "--")...)
	toks = append(toks, q(staging))
	return Command{toks: toks}
}

// RemoveStaging deletes a per-deployment staging directory after a failed
// upload or validation, so a staged .env never lingers on the host. Only a
// <root>/.staging/<name> path is accepted.
func RemoveStaging(staging string) Command {
	mustStaging(staging, "")
	toks := lit("rm", "-rf", "--")
	toks = append(toks, q(staging))
	return Command{toks: toks}
}

// RemoveFiles deletes the listed files inside the managed directory.
func RemoveFiles(dir string, files []string) Command {
	mustAbs("directory", dir)
	toks := lit("rm", "-f", "--")
	toks = append(toks, joinRel(dir, files)...)
	return Command{toks: toks}
}
