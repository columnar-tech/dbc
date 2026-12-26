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
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
)

const (
	statementType        = "https://in-toto.io/Statement/v1"
	releasePredicateType = "https://packslip.dev/release/v1"

	// SchemeKeyless and SchemeKey are the values of [Identity.Scheme].
	SchemeKeyless = "sigstore-oidc"
	SchemeKey     = "sigstore-key"

	// AttestedByVendor and AttestedByRepackager are the values of
	// [Statement.AttestedBy].
	AttestedByVendor     = "vendor"
	AttestedByRepackager = "repackager"
)

// Statement is a structurally valid Packslip release statement
// (https://packslip.dev/release/v1). It holds what dbc uses; resources,
// executables, evidence and release notes are checked but not kept.
type Statement struct {
	// Project names what was released, such as github.com/owner/repo, as
	// the signer wrote it.
	Project     string
	Version     *semver.Version
	PublishedAt time.Time
	// Source is nil when the statement does not say what it was built from.
	Source    *Source
	Artifacts []Artifact
	// Identity is what the statement says about its signer. The caller must
	// compare it with the verified [Claims].
	Identity Identity
	// AttestedBy is AttestedByVendor unless the statement says otherwise.
	AttestedBy string
	Extensions map[string]json.RawMessage
}

// Source is where a release was built from. Commit and Tag may be empty.
type Source struct {
	Repo   string
	Commit string
	Tag    string
}

// Artifact is one installable file of a release, with the digests that the
// statement's subject gives it.
type Artifact struct {
	Name string
	// OS, Arch and LibC are empty when the artifact does not depend on them,
	// and Variant is empty for the default build.
	OS, Arch, LibC, Variant string
	Format                  string
	Size                    int64
	// URL may be empty.
	URL string
	// SHA256 and SHA512 are lowercase hexadecimal. SHA512 may be empty.
	SHA256, SHA512 string
	// Provenance lists the URLs of build provenance, which is not verified.
	Provenance []string
	// Requires is nil when the statement gives no host requirements.
	Requires   *Requires
	Extensions map[string]json.RawMessage
}

// Requires is what an artifact needs from the host. Empty versions mean none
// was given.
type Requires struct {
	OSMin    string
	GlibcMin string
	// Libs is nil when the publisher did not check, and empty when no shared
	// library is needed.
	Libs []string
	Bin  []RequiredCommand
}

// RequiredCommand is a command that must be on PATH. Min may be empty.
type RequiredCommand struct {
	Name string
	Min  string
}

// Identity is a statement's description of its own signer.
type Identity struct {
	// Scheme is SchemeKeyless or SchemeKey.
	Scheme string
	KeyID  string
	// Issuer is the OIDC issuer. It is set for SchemeKeyless.
	Issuer string
	// PinWorkflow is false when the publisher asks consumers to hold later
	// releases to the repository rather than to the signing workflow.
	PinWorkflow bool
}

// ParseStatement reads the payload of a verified bundle and checks it against
// the structural rules of the specification. Unknown fields are ignored.
//
// It checks neither the signature nor the policy: payload must come from
// [Verified], and the caller must still compare the statement with the
// certificate, the requested project and version, and the downloaded files.
func ParseStatement(payload []byte) (*Statement, error) {
	r := &reader{err: checkDocument(payload)}
	s := r.statement(r.object(payload, "statement"))
	if r.err != nil {
		return nil, fmt.Errorf("packslip: invalid release statement: %w", r.err)
	}
	return s, nil
}

type digest struct{ sha256, sha512 string }

// envelope reads the in-toto statement around a predicate of predicateType. It
// returns the predicate and the digest of each subject by name.
func (r *reader) envelope(o object, predicateType string) (object, map[string]digest) {
	kind := r.string(o, "_type")
	r.check(kind == statementType, "_type is %q, want %q", kind, statementType)
	got := r.string(o, "predicateType")
	r.check(got == predicateType, "predicateType is %q, want %q", got, predicateType)

	r.check(o.has("subject"), "subject is missing")
	subjects := map[string]digest{}
	for _, subject := range r.objects(o, "subject") {
		name := r.string(subject, "name")
		_, dup := subjects[name]
		r.check(!dup, "duplicate subject %q", name)
		subjects[name] = r.digest(subject)
	}

	var raw json.RawMessage
	r.required(o, "predicate", &raw)
	return r.object(raw, "predicate"), subjects
}

func (r *reader) statement(o object) *Statement {
	p, subjects := r.envelope(o, releasePredicateType)

	s := &Statement{
		Project:    r.string(p, "project"),
		AttestedBy: AttestedByVendor,
		Extensions: r.extensions(p),
	}
	r.check(validProject(s.Project), "invalid project %q", s.Project)
	s.Version = r.version(p, "version")
	s.PublishedAt = r.timestamp(p, "published_at")
	r.optional(p, "notes_url")
	if p.has("attested_by") {
		s.AttestedBy = r.string(p, "attested_by")
		r.check(s.AttestedBy == AttestedByVendor || s.AttestedBy == AttestedByRepackager, "unknown attested_by %q", s.AttestedBy)
	}
	r.evidence(p)
	if p.hasValue("source") {
		source := r.object(p.members["source"], p.at("source"))
		s.Source = &Source{Repo: r.string(source, "repo")}
		s.Source.Commit, _ = r.optional(source, "commit")
		s.Source.Tag, _ = r.optional(source, "tag")
	}
	s.Identity = r.identity(p)

	commands := map[string]bool{}
	s.Artifacts = r.artifacts(p, subjects, commands)
	assets := r.resources(p, s, subjects, commands)
	for _, a := range s.Artifacts {
		assets[a.Name] = true
	}
	for name := range subjects {
		r.check(assets[name], "subject %q is neither an artifact nor a resource", name)
	}
	return s
}

func (r *reader) version(o object, key string) *semver.Version {
	text := r.string(o, key)
	v, err := semver.StrictNewVersion(text)
	r.check(err == nil, "%s: %q is not a semantic version", o.at(key), text)
	return v
}

// evidence checks what a publisher says it verified. dbc does not use it.
func (r *reader) evidence(o object) {
	for _, evidence := range r.objects(o, "evidence") {
		r.string(evidence, "kind")
		r.optional(evidence, "detail")
	}
}

// timestamp reads an RFC 3339 time. It also checks a pattern because
// time.Parse accepts more, such as an offset of 24 hours. RFC 3339 allows
// lowercase letters, which time.Parse does not.
func (r *reader) timestamp(o object, key string) time.Time {
	v := r.string(o, key)
	upper := strings.ToUpper(v)
	t, err := time.Parse(time.RFC3339, upper)
	r.check(err == nil && rfc3339.MatchString(upper), "%s: %q is not an RFC 3339 time", o.at(key), v)
	return t
}

func (r *reader) digest(o object) digest {
	var raw json.RawMessage
	r.required(o, "digest", &raw)
	values := r.object(raw, o.at("digest"))
	d := digest{sha256: r.string(values, "sha256")}
	r.check(sha256Hex.MatchString(d.sha256), "%s is not a lowercase SHA-256", values.at("sha256"))
	sha512, ok := r.optional(values, "sha512")
	r.check(!ok || sha512Hex.MatchString(sha512), "%s is not a lowercase SHA-512", values.at("sha512"))
	d.sha512 = sha512
	return d
}

func (r *reader) identity(p object) Identity {
	var raw json.RawMessage
	r.required(p, "identity", &raw)
	o := r.object(raw, p.at("identity"))
	id := Identity{Scheme: r.string(o, "scheme"), KeyID: r.string(o, "key_id"), PinWorkflow: true}
	id.Issuer, _ = r.optional(o, "issuer")
	r.check(id.Scheme == SchemeKeyless || id.Scheme == SchemeKey, "unknown signing scheme %q", id.Scheme)
	r.check(id.KeyID != "", "%s is empty", o.at("key_id"))
	r.check(id.Scheme != SchemeKey || minisignKeyID.MatchString(id.KeyID), "%s: invalid minisign key ID %q", o.at("key_id"), id.KeyID)
	r.check(id.Scheme != SchemeKeyless || id.Issuer != "", "%s is required for %s", o.at("issuer"), SchemeKeyless)
	if o.hasValue("pin_workflow") {
		r.required(o, "pin_workflow", &id.PinWorkflow)
	}
	return id
}

// artifacts reads the artifacts and adds the names of their executables to
// commands.
func (r *reader) artifacts(p object, subjects map[string]digest, commands map[string]bool) []Artifact {
	type selector struct{ os, arch, libc, variant, format string }
	names := map[string]bool{}
	selectors := map[selector]string{}
	var artifacts []Artifact
	for _, o := range r.objects(p, "artifacts") {
		a := Artifact{Name: r.string(o, "name")}
		r.check(!names[a.Name], "duplicate artifact %q", a.Name)
		names[a.Name] = true
		d, ok := subjects[a.Name]
		r.check(ok, "artifact %q has no subject", a.Name)
		a.SHA256, a.SHA512 = d.sha256, d.sha512

		a.OS = r.token(o, "os")
		a.Arch = r.token(o, "arch")
		a.LibC = r.token(o, "libc")
		a.Variant = r.token(o, "variant")
		a.Format = r.token(o, "format")
		r.check(a.Format != "", "%s is missing", o.at("format"))
		key := selector{a.OS, a.Arch, a.LibC, a.Variant, a.Format}
		other, dup := selectors[key]
		r.check(!dup, "nothing tells artifacts %q and %q apart", other, a.Name)
		selectors[key] = a.Name

		r.required(o, "size", &a.Size)
		r.check(a.Size >= 0, "%s is negative", o.at("size"))
		a.URL, _ = r.optional(o, "url")
		a.Provenance = r.strings(o, "provenance")
		a.Extensions = r.extensions(o)
		r.executables(o, a, commands)
		if o.hasValue("requires") {
			a.Requires = r.requires(r.object(o.members["requires"], o.at("requires")))
		}
		artifacts = append(artifacts, a)
	}
	r.check(len(artifacts) > 0, "a release needs at least one artifact")
	for _, a := range artifacts {
		if a.Requires == nil {
			continue
		}
		for _, c := range a.Requires.Bin {
			r.check(!commands[commandName(c.Name)], "artifact %q requires %q, which the release provides", a.Name, c.Name)
		}
	}
	return artifacts
}

// token reads an optional vocabulary token. The vocabularies are open.
func (r *reader) token(o object, key string) string {
	v, ok := r.optional(o, key)
	r.check(!ok || token.MatchString(v), "%s: invalid token %q", o.at(key), v)
	return v
}

func (r *reader) executables(o object, a Artifact, commands map[string]bool) {
	for i, raw := range r.list(o, "bin") {
		at := item(o.at("bin"), i)
		var path, name string
		if strings.HasPrefix(string(raw), "{") {
			bin := r.object(raw, at)
			path, name = r.string(bin, "path"), r.string(bin, "name")
		} else {
			r.decode(raw, at, &path)
			name = path[strings.LastIndex(path, "/")+1:]
		}
		name = commandName(name)
		r.check(path != "", "%s has no path", at)
		r.check(name != "" && !strings.Contains(name, "/") && commandName(name) == name, "%s: invalid command name %q", at, name)
		if bareFormat(a.Format) {
			want := a.Name
			if a.Format != "raw" {
				want = strings.TrimSuffix(want, "."+a.Format)
			}
			r.check(path == want, "%s is %q, want the bare executable %q", at, path, want)
		}
		commands[name] = true
	}
}

func (r *reader) requires(o object) *Requires {
	req := &Requires{Libs: r.strings(o, "libs")}
	req.OSMin, _ = r.optional(o, "os_min")
	req.GlibcMin, _ = r.optional(o, "glibc_min")
	for _, lib := range req.Libs {
		r.check(validFileName(lib), "%s: invalid library %q", o.path, lib)
	}
	r.unique(o.at("libs"), req.Libs)
	var names []string
	for _, bin := range r.objects(o, "bin") {
		c := RequiredCommand{Name: r.string(bin, "name")}
		r.check(validFileName(c.Name) && commandName(c.Name) == c.Name, "%s: invalid command name %q", bin.path, c.Name)
		least, ok := r.optional(bin, "min")
		r.check(!ok || minimumVersion.MatchString(least), "%s: invalid minimum version %q", bin.path, least)
		c.Min = least
		req.Bin = append(req.Bin, c)
		names = append(names, c.Name)
	}
	r.unique(o.at("bin"), names)
	return req
}

var (
	rfc3339   = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]([01]\d|2[0-3]):[0-5]\d)$`)
	sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)
	sha512Hex = regexp.MustCompile(`^[0-9a-f]{128}$`)
	token     = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*$`)
	// Publishers write a key ID in uppercase, but consumers ignore its case.
	minisignKeyID  = regexp.MustCompile(`^[0-9A-Fa-f]{16}$`)
	minimumVersion = regexp.MustCompile(`^[0-9][0-9A-Za-z.+-]*$`)
	hostLabel      = `[a-z0-9]([a-z0-9-]*[a-z0-9])?`
	projectName    = regexp.MustCompile(`^` + hostLabel + `(\.` + hostLabel + `)+(/[A-Za-z0-9._~-]+)*$`)
)

func validProject(name string) bool {
	if !projectName.MatchString(name) {
		return false
	}
	for segment := range strings.SplitSeq(name, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

// validFileName accepts the name of a library or command to look up on the
// host: no separators, spaces or control characters.
func validFileName(name string) bool {
	return name != "" && !strings.ContainsFunc(name, func(c rune) bool {
		return c == '/' || c == '\\' || c <= ' ' || c == 0x7f
	})
}

// commandName is a command as typed, without the .exe of older statements.
func commandName(name string) string {
	if i := len(name) - len(".exe"); i >= 0 && strings.EqualFold(name[i:], ".exe") {
		return name[:i]
	}
	return name
}

// bareFormat reports whether an artifact of this format is the executable
// itself rather than an archive that holds paths.
func bareFormat(format string) bool {
	switch format {
	case "raw", "gz", "xz", "zst", "bz2":
		return true
	}
	return false
}
