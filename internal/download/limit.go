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

// Package download bounds the bytes that dbc saves when it downloads a
// package archive.
package download

import (
	"errors"
	"fmt"
	"io"
)

// MaxArchiveBytes is the largest package archive that dbc downloads, 512 MiB.
// It bounds the compressed archive saved from the network; extracting it has
// its own limits (see config.defaultPackageArchiveLimits).
//
// The largest of the 750 archives in the central registry
// (https://dbc-cdn.columnar.tech) was 182,358,568 bytes (chdb v26.11.1 for
// linux_amd64) on 2026-12-02, with a median of 12,346,231 bytes, so 512 MiB
// leaves about 2.9 times headroom over it. mise caps its self-update download
// at the same 512 MiB; uv, aqua and cargo-binstall have no fixed download cap.
const MaxArchiveBytes int64 = 512 << 20

// ErrArchiveTooLarge reports a package archive larger than the download
// limit.
var ErrArchiveTooLarge = errors.New("package archive exceeds the download limit")

// tooLarge wraps ErrArchiveTooLarge with the limit, so the message tells
// how large an archive may be.
func tooLarge(limit int64) error {
	return fmt.Errorf("%w of %s", ErrArchiveTooLarge, formatSize(limit))
}

// formatSize spells a whole number of MiB as such, and other sizes in bytes.
func formatSize(n int64) string {
	const mib = 1 << 20
	if n >= mib && n%mib == 0 {
		return fmt.Sprintf("%d MiB", n/mib)
	}
	return fmt.Sprintf("%d bytes", n)
}

// CheckLength rejects a response whose declared length, such as an HTTP
// Content-Length, is over limit before any of it is read. A negative length
// means unknown and passes; CopyLimited still enforces the limit.
func CheckLength(length, limit int64) error {
	if length > limit {
		return tooLarge(limit)
	}
	return nil
}

// CopyLimited copies src to dst like io.Copy, but fails with an error that
// wraps ErrArchiveTooLarge when src holds more than limit bytes. It writes at
// most limit bytes to dst and returns the number of bytes written. Other read
// and write errors are returned as they are.
func CopyLimited(dst io.Writer, src io.Reader, limit int64) (int64, error) {
	n, err := io.Copy(dst, io.LimitReader(src, limit))
	if err != nil || n < limit {
		return n, err
	}
	// Exactly limit bytes so far: one more byte means the source is over the
	// limit. ReadFull does not mistake an empty read for the end.
	var probe [1]byte
	switch _, err := io.ReadFull(src, probe[:]); {
	case err == nil:
		return n, tooLarge(limit)
	case errors.Is(err, io.EOF):
		return n, nil
	default:
		return n, err
	}
}
