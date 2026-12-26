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
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"unicode/utf8"
)

// reader reads JSON values and keeps the first error, after which its methods
// return zero values. encoding/json alone is too lenient for a signed
// document: it matches struct fields regardless of case, keeps the last of
// duplicate keys, and leaves a field unset for null. Another reader of the
// same bytes could then see a different statement. checkDocument must
// have accepted the document first.
type reader struct{ err error }

// object holds the members of a JSON object. path names it in errors.
type object struct {
	path    string
	members map[string]json.RawMessage
}

func (r *reader) failf(format string, args ...any) {
	if r.err == nil {
		r.err = fmt.Errorf(format, args...)
	}
}

// check fails with the message unless ok.
func (r *reader) check(ok bool, format string, args ...any) {
	if !ok {
		r.failf(format, args...)
	}
}

// decode reads raw into out, whose type decides which JSON type is accepted.
func (r *reader) decode(raw json.RawMessage, path string, out any) {
	if r.err != nil {
		return
	}
	if isNull(raw) {
		r.failf("%s is null", path)
	} else if err := json.Unmarshal(raw, out); err != nil {
		r.failf("%s: %w", path, err)
	}
}

func (r *reader) object(raw json.RawMessage, path string) object {
	o := object{path: path}
	r.decode(raw, path, &o.members)
	return o
}

// checkDocument refuses data that readers of JSON could take differently: an
// object that repeats a key, or an escaped surrogate without its pair, which
// encoding/json replaces with U+FFFD. It covers values that this package passes
// on without reading, such as extensions.
func checkDocument(data []byte) error {
	if !utf8.Valid(data) || !json.Valid(data) {
		return errors.New("not valid JSON")
	}
	for _, escape := range escapes.FindAll(data, -1) {
		if loneSurrogate.Match(escape) {
			return fmt.Errorf("unpaired surrogate %s", escape)
		}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber() // a number that is not read may exceed float64
	return checkKeys(dec)
}

var (
	// escapes matches each escape in valid JSON, a surrogate pair as one.
	escapes       = regexp.MustCompile(`\\u[dD][89abAB]..\\u[dD][c-fC-F]..|\\u....|\\.`)
	loneSurrogate = regexp.MustCompile(`^\\u[dD][89a-fA-F]..$`)
)

// checkKeys reads one value from dec.
func checkKeys(dec *json.Decoder) error {
	start, err := dec.Token()
	if err != nil {
		return err
	}
	if start != json.Delim('{') && start != json.Delim('[') {
		return nil
	}
	seen := map[string]bool{}
	for dec.More() {
		if start == json.Delim('{') {
			token, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := token.(string)
			if !ok {
				return errors.New("invalid object key")
			}
			if seen[key] {
				return fmt.Errorf("duplicate key %q", key)
			}
			seen[key] = true
		}
		if err := checkKeys(dec); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

func isNull(raw json.RawMessage) bool { return string(bytes.TrimSpace(raw)) == "null" }

func (o object) at(key string) string { return o.path + "." + key }

func (o object) has(key string) bool {
	_, ok := o.members[key]
	return ok
}

// hasValue reports whether key is present and not null. An optional single
// value may be written as null.
func (o object) hasValue(key string) bool {
	raw, ok := o.members[key]
	return ok && !isNull(raw)
}

// required reads the member key into out.
func (r *reader) required(o object, key string, out any) {
	if !o.has(key) {
		r.failf("%s is missing", o.at(key))
		return
	}
	r.decode(o.members[key], o.at(key), out)
}

func (r *reader) string(o object, key string) string {
	var s string
	r.required(o, key, &s)
	return s
}

// optional reads an optional string and reports whether it is present, so
// that an empty string is not mistaken for an absent one.
func (r *reader) optional(o object, key string) (string, bool) {
	if !o.hasValue(key) {
		return "", false
	}
	return r.string(o, key), true
}

// list reads an optional array. It is nil only when absent.
func (r *reader) list(o object, key string) []json.RawMessage {
	if !o.has(key) {
		return nil
	}
	items := []json.RawMessage{}
	r.required(o, key, &items)
	return items
}

func (r *reader) strings(o object, key string) []string {
	items := r.list(o, key)
	if items == nil {
		return nil
	}
	values := make([]string, len(items))
	for i, raw := range items {
		r.decode(raw, item(o.at(key), i), &values[i])
	}
	return values
}

func (r *reader) objects(o object, key string) []object {
	items := r.list(o, key)
	values := make([]object, len(items))
	for i, raw := range items {
		values[i] = r.object(raw, item(o.at(key), i))
	}
	return values
}

func item(path string, i int) string { return fmt.Sprintf("%s[%d]", path, i) }

// extensions reads the namespaced data of o, whose keys name who defines it.
func (r *reader) extensions(o object) map[string]json.RawMessage {
	const key = "extensions"
	if !o.has(key) {
		return nil
	}
	members := r.object(o.members[key], o.at(key)).members
	_, empty := members[""]
	r.check(!empty, "%s has an empty key", o.at(key))
	return members
}

// unique fails when values has a duplicate.
func (r *reader) unique(path string, values []string) {
	seen := make(map[string]bool, len(values))
	for _, v := range values {
		r.check(!seen[v], "%s has a duplicate %q", path, v)
		seen[v] = true
	}
}
