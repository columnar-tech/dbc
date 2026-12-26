# Test fixtures

## Conformance vectors

`statement-validity.json`, `forge-identity.json` and `signer-fingerprint.json`
are unmodified copies of the Packslip conformance vectors. dbc supports only
github.com projects, so the test expects the GitLab cases of
`forge-identity.json` to be refused. It does not use `signer_continues` yet.

- Source: https://github.com/jdx/packslip/tree/v1.13.0/tests/conformance
- SHA-256:
  - `statement-validity.json`: cf5d2f78fb4381624c764187d5918da8ce1e06f5add06f1c4cc1f8c6f322fbdd
  - `forge-identity.json`: c67316a2d923e80fa77e60852e772f0b978721648bb74d5ddf2f9b931a222a16
  - `signer-fingerprint.json`: 457aa813294ef34690efa340322dfbc8a2b2565a2d84d73f3a3383641b29340b
- License:

  MIT License

  Copyright (c) 2026 Jeff Dickey

  Permission is hereby granted, free of charge, to any person obtaining a copy
  of this software and associated documentation files (the "Software"), to deal
  in the Software without restriction, including without limitation the rights
  to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
  copies of the Software, and to permit persons to whom the Software is
  furnished to do so, subject to the following conditions:

  The above copyright notice and this permission notice shall be included in all
  copies or substantial portions of the Software.

  THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
  IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
  FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
  AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
  LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
  OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
  SOFTWARE.
