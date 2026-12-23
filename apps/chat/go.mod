module github.com/cxjava/open-xiaoai/apps/chat

go 1.27

require (
	github.com/coder/websocket v1.8.15
	github.com/cxjava/open-xiaoai/apps/client v0.0.0
	github.com/cxjava/open-xiaoai/pkg/music v0.0.0
	github.com/sashabaranov/go-openai v1.42.0
	gopkg.in/yaml.v3 v3.0.1
	modernc.org/sqlite v1.64.0
)

require (
	github.com/bogem/id3v2/v2 v2.1.4 // indirect
	github.com/cxjava/open-xiaoai/pkg/lx-go v0.0.0-20260819065646-c0934c5f6c9c // indirect
	github.com/dhowden/tag v0.0.0-20240417053706-3d75831295e8 // indirect
	github.com/dlclark/regexp2/v2 v2.7.1 // indirect
	github.com/dop251/base64dec v0.0.0-20231022112746-c6c9f9a96217 // indirect
	github.com/dop251/goja v0.0.0-20260806115107-493f22071ef6 // indirect
	github.com/dop251/goja_nodejs v0.0.0-20260212111938-1f56ff5bcf14 // indirect
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/go-sourcemap/sourcemap v2.1.4+incompatible // indirect
	github.com/google/pprof v0.0.0-20261016150608-1facf8f91b50 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/skip2/go-qrcode v0.0.0-20200617195104-da1b6568686e // indirect
	golang.org/x/sync v0.24.0 // indirect
	golang.org/x/sys v0.49.0 // indirect
	golang.org/x/text v0.41.0 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
)

replace (
	github.com/cxjava/open-xiaoai/apps/client => ../client
	github.com/cxjava/open-xiaoai/pkg/lx-go => ../../pkg/lx-go
	github.com/cxjava/open-xiaoai/pkg/music => ../../pkg/music
)
