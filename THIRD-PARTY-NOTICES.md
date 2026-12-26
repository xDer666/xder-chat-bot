# Third-Party Notices / 第三方组件许可

XDerChatBot — Copyright 2026 xDer666

This project is licensed under the GNU Affero General Public License v3.0
(AGPL-3.0). The full license text is in the [LICENSE](LICENSE) file.

This project includes software developed by third parties. The main
components are listed below with their licenses and upstream projects.
The list is informational: the authoritative terms are those shipped with
each component. All licenses listed here are compatible with AGPL-3.0.

## Go backend (apps/server, see go.mod)

- github.com/k2-fsa/sherpa-onnx-go v1.13.8 - Apache-2.0
  https://github.com/k2-fsa/sherpa-onnx-go
  (including the sherpa-onnx-go-windows / -linux / -macos v1.13.8 modules)
- sherpa-onnx runtime libraries - Apache-2.0
  https://github.com/k2-fsa/sherpa-onnx
- modernc.org/sqlite v1.64.0 - BSD-3-Clause
  https://gitlab.com/cznic/sqlite
- modernc.org/libc - BSD-3-Clause, modernc.org/mathutil - BSD-3-Clause,
  modernc.org/memory - BSD-3-Clause
- golang.org/x/sys - BSD-3-Clause
- github.com/google/uuid - BSD-3-Clause
- github.com/remyoudompheng/bigfft - BSD-3-Clause
- github.com/dustin/go-humanize - MIT
- github.com/mattn/go-isatty - MIT
- github.com/ncruces/go-strftime - MIT

## Web frontend (apps/web, see package.json)

- react / react-dom 19.3.1 - MIT
- @mantine/core, @mantine/form, @mantine/hooks 9.9.1 - MIT
- @tanstack/react-query 5.108.9 - MIT
- motion 15.0.3 - MIT
- react-router 8.5.5 - MIT
- react-markdown 10.1.0 - MIT
- remark-gfm 4.0.1 - MIT
- eventsource-parser 4.1.3 - MIT
- typebox 1.4.12 - MIT

## Build and test tooling (devDependencies, not part of the runtime bundle)

- vite 8.4.5 - MIT
- @vitejs/plugin-react 6.4.0 - MIT
- vitest 5.1.2 - MIT
- eslint 10.17.0 - MIT
- prettier 3.10.3 - MIT
- typescript-eslint 8.77.0 - MIT
- typescript 6.0.3 - Apache-2.0
- @playwright/test 1.66.1 - Apache-2.0

## Corpora downloaded at runtime (NOT distributed with this repository)

- chinese-meme-dict - CC BY 4.0 (authors: sky, Nan / 楠)
  https://github.com/re-skylar/chinese-meme-dict
- CPED (Chinese Personalized Emotion Dialogues) - Apache-2.0
  South China University of Technology
  https://github.com/scutcyr/CPED

## Models and binaries downloaded at runtime (NOT distributed with this repository)

- Breeze-TTS-2.cpp - Apache-2.0
  https://github.com/HoppouAI/Breeze-TTS-2.cpp
- sherpa-onnx speech models (e.g. SenseVoice) - see the upstream model cards
- bge-small-zh-v1.5 ONNX embedding model - see the upstream model card
