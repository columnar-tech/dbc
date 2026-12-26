// Copyright 2026 Columnar Technologies Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package packslip

import (
	"regexp"
	"slices"
	"strings"
)

var shellName = regexp.MustCompile(`^[a-z0-9_-]+$`)

// resources checks what the release ships beside its artifacts and returns
// the subjects that they use. dbc installs none of them, but the statement is
// invalid when one of them is.
func (r *reader) resources(p object, s *Statement, subjects map[string]digest, commands map[string]bool) map[string]bool {
	assets := map[string]bool{}
	for _, o := range r.objects(p, "resources") {
		kind := r.string(o, "kind")
		r.check(kind != "", "%s is empty", o.at("kind"))
		r.extensions(o)

		archive, hasArchive := r.optional(o, "archive")
		asset, hasAsset := r.optional(o, "asset")
		repo, hasRepo := r.optional(o, "repo")
		exec := r.strings(o, "exec")
		sources := 0
		for _, has := range []bool{hasArchive, hasAsset, hasRepo, len(exec) > 0} {
			if has {
				sources++
			}
		}
		r.check(sources == 1, "%s needs exactly one of archive, asset, repo and exec", o.path)

		r.scope(o, s.Artifacts, hasArchive)
		r.check(!hasArchive || validRelativePath(archive), "%s: invalid path %q", o.at("archive"), archive)
		if hasAsset {
			_, ok := subjects[asset]
			r.check(ok, "%s: %q has no subject", o.at("asset"), asset)
			assets[asset] = true
		}
		if hasRepo {
			r.check(validRelativePath(repo), "%s: invalid path %q", o.at("repo"), repo)
			r.check(s.Source != nil && s.Source.Commit != "", "%s needs source.commit", o.at("repo"))
		}
		if len(exec) > 0 {
			r.check(commands[commandName(exec[0])], "%s: %q is not an executable of the release", o.at("exec"), exec[0])
		}
		env := r.environment(o)
		r.check(len(env) == 0 || len(exec) > 0, "%s needs exec", o.at("env"))
		_, hasURL := r.optional(o, "url")
		r.check(!hasURL || hasAsset, "%s needs asset", o.at("url"))

		bin, hasBin := r.optional(o, "bin")
		knownBin := hasBin && commands[commandName(bin)]
		format, hasFormat := r.optional(o, "format")
		name, _ := r.optional(o, "name")
		shell, hasShell := r.optional(o, "shell")
		shells := r.strings(o, "shells")
		if o.has("files") {
			r.check(kind == "skill" && hasRepo, "%s needs a skill with a repo source", o.at("files"))
			r.skillFiles(o)
		}
		switch kind {
		case "completion", "man":
			r.check(!hasBin || knownBin, "%s: %q is not an executable of the release", o.at("bin"), bin)
			r.check(hasBin || len(commands) <= 1, "%s is required when a release has several executables", o.at("bin"))
			if kind == "completion" {
				r.completion(o, exec, env, shell, hasShell, shells)
			}
		case "cli-spec":
			r.check(hasFormat && knownBin, "%s needs a format and an executable of the release, got %q and %q", o.path, format, bin)
		case "skill":
			r.check(name != "" && !strings.Contains(name, "/"), "%s: invalid name %q", o.path, name)
		case "app":
			r.check(hasArchive, "%s needs an archive source", o.path)
		case "sbom":
			r.check(hasFormat && len(exec) == 0, "%s needs a format and a source other than exec", o.path)
		}
	}
	return assets
}

// scope checks the platform and the artifact that a resource is limited to.
func (r *reader) scope(o object, artifacts []Artifact, inArchive bool) {
	goos, arch, libc := r.token(o, "os"), r.token(o, "arch"), r.token(o, "libc")
	name, ok := r.optional(o, "artifact")
	if !ok {
		return
	}
	fits := slices.ContainsFunc(artifacts, func(a Artifact) bool {
		return a.Name == name && (goos == "" || goos == a.OS) && (arch == "" || arch == a.Arch) &&
			(libc == "" || libc == a.LibC) && !(inArchive && bareFormat(a.Format))
	})
	r.check(fits, "%s: no artifact %q that the resource fits", o.at("artifact"), name)
}

func (r *reader) environment(o object) map[string]string {
	if !o.has("env") {
		return nil
	}
	env := map[string]string{}
	members := r.object(o.members["env"], o.at("env"))
	for name := range members.members {
		r.check(name != "" && !strings.ContainsAny(name, "=\x00"), "%s: invalid name %q", members.path, name)
		env[name] = r.string(members, name)
	}
	return env
}

func (r *reader) completion(o object, exec []string, env map[string]string, shell string, hasShell bool, shells []string) {
	r.check(hasShell != (len(shells) > 0), "%s needs exactly one of shell and shells", o.path)
	if hasShell {
		r.check(shellName.MatchString(shell), "%s: invalid shell %q", o.path, shell)
		r.check(len(exec) == 0, "%s: exec needs shells rather than shell", o.path)
		return
	}
	for _, name := range shells {
		r.check(shellName.MatchString(name), "%s: invalid shell %q", o.path, name)
	}
	const placeholder = "{shell}"
	mentioned := slices.ContainsFunc(exec, func(arg string) bool { return strings.Contains(arg, placeholder) })
	for _, value := range env {
		mentioned = mentioned || strings.Contains(value, placeholder)
	}
	r.check(len(exec) > 0 && mentioned, "%s: shells needs an exec that uses %s", o.path, placeholder)
}

func (r *reader) skillFiles(o object) {
	var paths []string
	for _, file := range r.objects(o, "files") {
		path := r.string(file, "path")
		r.check(validFilePath(path), "%s: invalid path %q", file.path, path)
		r.digest(file)
		paths = append(paths, path)
	}
	r.unique(o.at("files"), paths)
	r.check(slices.Contains(paths, "SKILL.md"), "%s has no SKILL.md", o.at("files"))
}

// validRelativePath accepts a path in an archive or a repository.
func validRelativePath(path string) bool {
	for segment := range strings.SplitSeq(path, "/") {
		if segment == "" || segment == ".." {
			return false
		}
	}
	return true
}

func validFilePath(path string) bool {
	return validRelativePath(path) && !strings.ContainsAny(path, "\\\x00") &&
		!slices.Contains(strings.Split(path, "/"), ".")
}
