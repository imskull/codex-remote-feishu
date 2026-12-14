# Local formula image runtime

> Type: `general`
> Updated: `2026-12-14`
> Summary: Render readable, tightly cropped formula images for left-aligned native card image components.

After a successful install, packaged-install or local-upgrade, the launcher
automatically provisions the optional formula runtime using the host's Node.js
and npm. Invalid or failed installation attempts do not download dependencies.
The daemon may already be running when provisioning completes; each message
locates the runtime anew, so the next message can render without a restart.
Provisioning failures emit a diagnostic and
preserve an existing runtime; messages retain their raw formula text when image
rendering is unavailable. Provisioning never changes daemon credentials.

For repository builds, run `node scripts/mathimage/provision.cjs` once. The
runtime lives in the OS user cache under `codex-remote/mathimage-v1`. Override
`CODEX_REMOTE_MATHIMAGE_RUNTIME` to select another directory. An offline sidecar
directory named `mathimage` next to the executable takes precedence over cache.

`node scripts/mathimage/package-runtime.cjs dist` builds a native runtime archive
containing Node, pinned npm dependencies, helper and Chromium. The math image
runtime workflow builds Windows amd64, macOS amd64/arm64 and Linux amd64/arm64
archives. Production/tracker releases and dev-latest publishing call the reusable
runtime workflow after publishing the base assets, passing the exact build
commit and destination release tag. Manual runtime dispatch can specify a ref
and an existing release tag; an empty tag produces workflow artifacts only.
This avoids relying on release events from GitHub's workflow token. Extract the archive next to
the executable for an offline install. Linux also requires Chromium system
libraries; provisioning does not elevate privileges or install system packages.

Rendering uses KaTeX 0.16.22 and Playwright 1.56.1 with its pinned Chromium build.
No network access or dependency downloads occur during message sending. Source
is passed over stdin, limited to 8 KiB per formula and 64 formulas per batch.
The renderer rejects unsupported commands, unsafe trusted commands, excessive
expansion and images larger than 3200 by 2400 physical pixels. A 15 second batch
deadline closes Chromium; forced cancellation kills the process tree.

Formula PNGs use a tightly cropped white canvas with 2 CSS pixels of padding.
Display math uses 20px text and inline math uses 16px text; both align left.
There is no minimum canvas width. Left-aligned native card image components use
the PNG's intrinsic dimensions divided by two, bounded proportionally at
580 by 999 CSS pixels, without magnifying short expressions to fill the card.
Math embedded in Markdown structures that cannot safely be split into blocks
keeps its readable LaTeX fallback. Renderer width is bounded at 1600 CSS pixels.
The runtime marker is a SHA256
fingerprint of the dependency lock and rendering helper, so renderer fixes
invalidate existing runtime caches and install/upgrade reprovisions them.
Message delivery rejects a mismatched runtime fingerprint and retains text
fallback until provisioning completes, so an older padded renderer cannot feed
the new intrinsic-width card layout.

Run real PNG and cancellation checks after provisioning:
`CODEX_MATHIMAGE_SMOKE=1 go test ./internal/mathimage -v` (set the environment
variable using the platform's shell syntax).
