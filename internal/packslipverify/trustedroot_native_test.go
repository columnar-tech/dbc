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

//go:build !js

package packslipverify

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/columnar-tech/dbc/internal/fslock"
	"github.com/columnar-tech/dbc/internal/packslip"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tuf"
)

func fixtureTrustedRoot(t testing.TB) *root.TrustedRoot {
	t.Helper()
	tr, err := root.NewTrustedRootFromJSON(readFile(t, fixtureRoot))
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// tufVerifier returns a verifier that loads its root through loader, using the
// real cache-lock and fetcher plumbing.
func tufVerifier(t testing.TB, cacheDir string, client *http.Client, loader rootLoader) *nativeVerifier {
	t.Helper()
	v, err := New(Config{CacheDir: cacheDir, HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}
	nv := v.(*nativeVerifier)
	nv.loadRoot = loader
	return nv
}

func verifyFixture(ctx context.Context, v packslip.Verifier, t testing.TB) (*packslip.Verified, error) {
	return v.VerifyKeyless(ctx, readFile(t, fixtureBundle), githubIssuer)
}

func TestTUFRootLoadedOnEveryCall(t *testing.T) {
	tr := fixtureTrustedRoot(t)
	var calls atomic.Int32
	failNext := true
	v := tufVerifier(t, t.TempDir(), nil, func(*tuf.Options) (*root.TrustedRoot, error) {
		calls.Add(1)
		if failNext {
			failNext = false
			return nil, errors.New("tuf unavailable")
		}
		return tr, nil
	})
	// A failed load is reported, and does not poison the verifier.
	if got, err := verifyFixture(context.Background(), v, t); err == nil || got != nil {
		t.Fatalf("first call = %v, %v; want error", got, err)
	}
	for i := range 2 {
		if _, err := verifyFixture(context.Background(), v, t); err != nil {
			t.Fatalf("call %d: %v", i+2, err)
		}
	}
	// Each call loaded the root again: a past success is not cached in memory.
	if got := calls.Load(); got != 3 {
		t.Fatalf("loader calls = %d, want 3", got)
	}
}

func TestTUFOptionsAreFreshPerCall(t *testing.T) {
	tr := fixtureTrustedRoot(t)
	cacheDir := t.TempDir()
	var seen []*tuf.Options
	v := tufVerifier(t, cacheDir, nil, func(o *tuf.Options) (*root.TrustedRoot, error) {
		seen = append(seen, o)
		if o.CachePath != cacheDir || o.Fetcher == nil || o.Context == nil || o.DisableLocalCache {
			t.Errorf("unexpected options: %+v", o)
		}
		return tr, nil
	})
	for range 2 {
		if _, err := verifyFixture(context.Background(), v, t); err != nil {
			t.Fatal(err)
		}
	}
	if len(seen) != 2 || seen[0] == seen[1] || seen[0].Fetcher == seen[1].Fetcher {
		t.Fatal("options or fetcher reused across calls")
	}
}

// fetchViaOptions makes the HTTP request go-tuf would make, through the
// per-call fetcher built by the verifier.
func fetchViaOptions(url string, tr *root.TrustedRoot) rootLoader {
	return func(o *tuf.Options) (*root.TrustedRoot, error) {
		if _, err := o.Fetcher.DownloadFile(url, 1<<10, time.Minute); err != nil {
			return nil, err
		}
		return tr, nil
	}
}

func TestTUFCancelDuringHTTPThenOtherCallerSucceeds(t *testing.T) {
	tr := fixtureTrustedRoot(t)
	var hold atomic.Bool
	hold.Store(true)
	started := make(chan struct{}, 1)
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hold.Load() {
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-stop:
			}
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	defer close(stop) // before srv.Close, which waits for the handler

	client := srv.Client()
	v := tufVerifier(t, t.TempDir(), client, fetchViaOptions(srv.URL+"/metadata", tr))

	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	errCh := make(chan error, 1)
	go func() {
		_, err := verifyFixture(ctxA, v, t)
		errCh <- err
	}()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("request did not reach the server")
	}
	cancelA()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled caller: err = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancelled caller did not return")
	}

	hold.Store(false)
	if _, err := verifyFixture(context.Background(), v, t); err != nil {
		t.Fatalf("second caller on the same verifier: %v", err)
	}
}

func TestTUFCancelledBeforeAndDuringLoad(t *testing.T) {
	tr := fixtureTrustedRoot(t)
	var calls atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	v := tufVerifier(t, t.TempDir(), nil, func(*tuf.Options) (*root.TrustedRoot, error) {
		calls.Add(1)
		cancel() // the loader returns a root from a warm cache, but the caller left
		return tr, nil
	})
	if got, err := verifyFixture(ctx, v, t); !errors.Is(err, context.Canceled) || got != nil {
		t.Fatalf("got %v, %v; want context.Canceled", got, err)
	}
	// Already cancelled at entry: the loader is not called.
	calls.Store(0)
	if _, err := verifyFixture(ctx, v, t); !errors.Is(err, context.Canceled) || calls.Load() != 0 {
		t.Fatalf("err = %v, loader calls = %d", err, calls.Load())
	}
}

func TestTUFCacheLockWaitIsCancellable(t *testing.T) {
	cacheDir := t.TempDir()
	lock, err := fslock.Acquire(filepath.Join(cacheDir, "tuf.lock"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := lock.Release(); err != nil {
			t.Error(err)
		}
	}()
	var calls atomic.Int32
	v := tufVerifier(t, cacheDir, nil, func(*tuf.Options) (*root.TrustedRoot, error) {
		calls.Add(1)
		return fixtureTrustedRoot(t), nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	got, err := verifyFixture(ctx, v, t)
	if err == nil || got != nil {
		t.Fatalf("got %v, %v; want error", got, err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want deadline exceeded", err)
	}
	if time.Since(start) > 5*time.Second || calls.Load() != 0 {
		t.Errorf("waited %v, loader calls %d", time.Since(start), calls.Load())
	}
}

func TestTUFVerifiersOnOneCacheDirAreSerialized(t *testing.T) {
	tr := fixtureTrustedRoot(t)
	cacheDir := t.TempDir()
	var active, maxActive atomic.Int32
	loader := func(*tuf.Options) (*root.TrustedRoot, error) {
		n := active.Add(1)
		for {
			m := maxActive.Load()
			if n <= m || maxActive.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
		active.Add(-1)
		return tr, nil
	}
	var wg sync.WaitGroup
	for range 4 {
		v := tufVerifier(t, cacheDir, nil, loader) // separate Verifiers, same cache
		wg.Go(func() {
			if _, err := verifyFixture(context.Background(), v, t); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := maxActive.Load(); got != 1 {
		t.Fatalf("max concurrent loaders = %d, want 1", got)
	}
}

func TestTUFStaticRootDoesNoNetworkCacheOrLock(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "never-created")
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("unexpected HTTP request")
		return nil, errors.New("no network")
	})}
	v, err := New(Config{TrustedRootJSON: readFile(t, fixtureRoot), HTTPClient: client, CacheDir: cacheDir})
	if err != nil {
		t.Fatal(err)
	}
	v.(*nativeVerifier).loadRoot = func(*tuf.Options) (*root.TrustedRoot, error) {
		t.Error("TUF loader called with a static root")
		return nil, errors.New("no tuf")
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := verifyFixture(context.Background(), v, t); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if _, err := os.Stat(cacheDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("cache directory was created (stat err = %v)", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTUFDoesNotMutateCallerHTTPClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	transport := srv.Client().Transport
	client := &http.Client{Transport: transport, Timeout: 17 * time.Second}
	before := *client

	v := tufVerifier(t, t.TempDir(), client, fetchViaOptions(srv.URL, fixtureTrustedRoot(t)))
	if _, err := verifyFixture(context.Background(), v, t); err != nil {
		t.Fatal(err)
	}
	if client.Transport != before.Transport || client.Timeout != before.Timeout ||
		client.CheckRedirect != nil || client.Jar != nil {
		t.Fatalf("caller's HTTP client was modified: %+v", client)
	}
}

// These requests go through the real TUF loader, up to the injected transport.
func TestTUFRedirects(t *testing.T) {
	errRefused := errors.New("refused by the caller")
	errMirror := errors.New("mirror unavailable")
	for name, tc := range map[string]struct {
		location string
		policy   func(*http.Request, []*http.Request) error
		wantIs   error
		wantText string
	}{
		"downgrade": {
			location: "http://mirror.example/root.json?token=SECRET",
			wantText: "refusing HTTPS to HTTP redirect",
		},
		"followed": {
			location: "https://mirror.example/root.json?token=SECRET",
			wantIs:   errMirror,
		},
		"relative refused by the caller": {
			location: "/root.json?token=SECRET",
			policy:   func(*http.Request, []*http.Request) error { return errRefused },
			wantIs:   errRefused,
		},
		"redirect loop": {
			location: "/root.json?token=SECRET",
			wantText: "stopped after 10 redirects",
		},
		"invalid": {
			location: "/%zz?token=SECRET",
			wantText: "failed to parse Location header",
		},
	} {
		t.Run(name, func(t *testing.T) {
			client := &http.Client{CheckRedirect: tc.policy, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Scheme != "https" {
					t.Errorf("request over plain HTTP: %s", r.URL)
				}
				if got := r.Header.Get("Referer"); got != "" {
					t.Errorf("Referer = %q, want none", got)
				}
				location := tc.location
				switch r.URL.Host {
				case "mirror.example": // a second hop, whose previous URL has the query
					location = "https://last.example/root.json"
				case "last.example":
					return nil, errMirror
				}
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": {location}},
					Body:       http.NoBody,
					Request:    r,
				}, nil
			})}
			v, err := New(Config{CacheDir: t.TempDir(), HTTPClient: client})
			if err != nil {
				t.Fatal(err)
			}
			got, err := verifyFixture(context.Background(), v, t)
			if err == nil || got != nil {
				t.Fatalf("got %v, %v; want error", got, err)
			}
			t.Log(err)
			if strings.Contains(err.Error(), "SECRET") {
				t.Errorf("error shows the redirect query: %v", err)
			}
			if tc.wantIs != nil && !errors.Is(err, tc.wantIs) {
				t.Errorf("err = %v, want %v", err, tc.wantIs)
			}
			if !strings.Contains(err.Error(), tc.wantText) {
				t.Errorf("err = %v, want %q", err, tc.wantText)
			}
		})
	}
}

func TestRequestErrorHidesRequestedURLSecrets(t *testing.T) {
	// The space in the query would end the URL in a search through the text.
	u, err := url.Parse("https://user:SECRET@mirror.example/root.json?token=a SECRET#SECRET")
	if err != nil {
		t.Fatal(err)
	}
	got := (&requestError{url: u, err: errors.New("unavailable")}).Error()
	if want := "request to https://mirror.example/root.json: unavailable"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}

// Not parallel: it replaces a process-wide variable.
func TestNewWithReplacedDefaultTransport(t *testing.T) {
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	http.DefaultTransport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("replaced")
	})
	if _, err := New(Config{CacheDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
}

func TestNewTUFConfig(t *testing.T) {
	if _, err := New(Config{CacheDir: "relative/dir"}); err == nil {
		t.Error("relative CacheDir accepted")
	}
	v, err := New(Config{CacheDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	nv := v.(*nativeVerifier)
	if nv.httpClient == nil || nv.httpClient.Timeout == 0 {
		t.Errorf("default HTTP client has no overall timeout: %+v", nv.httpClient)
	}
	tr, ok := nv.httpClient.Transport.(*http.Transport)
	if !ok || tr.TLSHandshakeTimeout == 0 || tr.ResponseHeaderTimeout == 0 || tr.DialContext == nil {
		t.Errorf("default transport lacks timeouts: %+v", nv.httpClient.Transport)
	}
}

func TestNewDefaultCacheDir(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses XDG_CACHE_HOME")
	}
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	v, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := v.(*nativeVerifier).cacheDir, filepath.Join(cache, "columnar", "dbc", "sigstore-tuf"); got != want {
		t.Errorf("default cache dir = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(cache, "columnar")); !os.IsNotExist(err) {
		t.Errorf("New created the cache directory: %v", err)
	}
}
