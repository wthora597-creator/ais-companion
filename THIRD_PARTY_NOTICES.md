# Third-party notices and build sources

These notices apply to the listed upstream components. The host applications are
referenced for interoperability and are distributed by their upstream projects.

- AIStudio2API is pinned to `3a85bded75697e23025a9ac7875b27005d7732e2`. The MIT
  notice is in [licenses/AIStudio2API-MIT.txt](licenses/AIStudio2API-MIT.txt).
  The full upstream source and the companion build overlays are available.
  [Pinned AIStudio2API source](https://github.com/Mag1cFall/AIStudio2API/tree/3a85bded75697e23025a9ac7875b27005d7732e2)
- The Windows and full-engine Android builds contain SpiderMonkey built from the
  Mag1cFall Firefox source at `3fcda79339ccf7a674f7048c0bf129998cb5ba20`.
  The covered source files are supplied under their source notices, including
  [MPL 2.0](https://www.mozilla.org/MPL/2.0/). Obtain the corresponding source from
  the pinned tree or source archive. The build steps are in
  [README](README.md) and [Android native build](docs/android-native.md).
  [Pinned Firefox source](https://github.com/Mag1cFall/firefox/tree/3fcda79339ccf7a674f7048c0bf129998cb5ba20) ·
  [Corresponding source archive](https://github.com/Mag1cFall/firefox/archive/3fcda79339ccf7a674f7048c0bf129998cb5ba20.tar.gz) ·
  [Source license notice](licenses/Firefox-LICENSE.txt)
- The native builds use the pinned WebP release
  `v1.6.0-aistudio2api.1` at `4fa21912338357f89e4fd51cf2368325b59e9bd9`.
  [Pinned libwebp source](https://github.com/Mag1cFall/libwebp/tree/4fa21912338357f89e4fd51cf2368325b59e9bd9) ·
  [Copyright and license](licenses/libwebp-COPYING.txt) · [Patent notice](licenses/libwebp-PATENTS.txt)
- Go toolchains and standard libraries retain the Go license. The prototype uses
  Go 1.26.6 and Go 1.27.4 by target. The development tooling and linked transitive
  dependencies retain their respective notices.
  [Go license](licenses/Go-LICENSE.txt) · [Go releases](https://go.dev/dl/)
- The research archive includes original replay scripts and recorded results.
  The DeconstructedCube runtime is referenced in the research and is absent from
  the companion builds. See the upstream [research reference](https://github.com/DeconstructedCube/aistudio-api)
  and the exact pins in [research evidence](research/cube-lab/results/source-pins.txt).

The pinned Firefox tree provides its [third-party license index](https://github.com/Mag1cFall/firefox/blob/3fcda79339ccf7a674f7048c0bf129998cb5ba20/toolkit/content/license.html.mako). Android NDK and LLVM runtime notices are included. [NDK notices](licenses/Android-NDK-NOTICE.txt) · [LLVM notices](licenses/LLVM-NDK-NOTICE.txt)

[Linked Go dependency notices and versions](licenses/go-dependencies/)
