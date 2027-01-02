<div align="center">

# AxonCode

**ターミナルでコードの理解、タスクの計画、変更を行う AI コーディングアシスタント。**

DeepSeek・OpenAI 互換 API 対応 · コードグラフとローカル OCR を内蔵 · Go 製

[クイックスタート](#クイックスタート) · [使い方](#使い方) · [設定と拡張](#設定と拡張) · [開発](#開発) · [简体中文](README.md) · [English](README.en.md) · [한국어](README.ko.md)

[![Go](https://img.shields.io/badge/Go-1.26.0%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/) [![License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE) ![Platforms](https://img.shields.io/badge/platform-Windows%20%7C%20macOS%20%7C%20Linux-lightgrey)

<img src="assets/demo.gif" alt="AxonCode ターミナルデモ" width="840" />

</div>

AxonCode はプロジェクトディレクトリで動作します。コードの説明、呼び出し元の検索、ファイルの変更、タスクの実行を自然言語で依頼できます。必要に応じてプロジェクトを読み、ツールを呼び出します。既定のレビューモード では、ファイルの書き込みとシェルコマンドの実行前に確認を求めます。

## 特徴

- **コードナビゲーション**：内蔵コードグラフで定義、参照、呼び出し、実装、変更の影響範囲を検索。Go は `go/types` で解析します。
- **モデルの選択**：DeepSeek、Xiaomi MiMo、Kimi、Qwen、およびカスタムの OpenAI 互換 API に対応。flash と pro を別々に設定し、手動で切り替えます。
- **タスク実行**：Todo で順序付き作業を追跡し、Plan DAG で独立した作業を並行実行。JavaScript Workflow として再利用可能な手順を保存できます。
- **3 つのインターフェース**：対話型ターミナル、ブラウザーの Web パネル、スクリプトやパイプ向けの `exec`。
- **セッションの保存**：会話とツール呼び出しの復元、複数セッションの切り替え、長いコンテキストの圧縮に対応。
- **拡張機能**：MCP、Skills、ファイル参照、ローカル OCR に対応。OCR モデルは初回使用時にダウンロードします。
- **操作の制御**：読み取り専用、自動、レビューの各モードと native / Docker サンドボックスを提供。

## クイックスタート

### 必要な環境

- Windows、macOS、Linux。ソースからのビルドには [Go 1.26.0 以降](https://go.dev/dl/)が必要です。
- 対応モデルサービスと API キー。OCR は初回使用時にモデルをダウンロードします。
- Windows で ONNX Runtime DLL の初期化に失敗する場合、アーキテクチャに合う [Microsoft Visual C++ ランタイム](https://learn.microsoft.com/cpp/windows/latest-supported-vc-redist)を確認してください。

### 1. 取得してビルド

```bash
git clone https://github.com/Lzcwbcgs/AxonCode.git
cd AxonCode
```

Windows PowerShell：

```powershell
go build -o axoncode.exe .
```

macOS / Linux：

```bash
go build -o axoncode .
```

[GitHub Releases](https://github.com/Lzcwbcgs/AxonCode/releases) から OS とアーキテクチャに合うパッケージをダウンロードすることもできます。

### 2. プロジェクトで起動

実行ファイルは AxonCode のソースディレクトリに作成されます。`PATH` に追加してから、作業対象のプロジェクトで実行します。

```bash
cd /path/to/your/project
axoncode
```

Windows PowerShell では `cd C:\path\to\your\project` のように指定します。`PATH` に追加していない場合は `& "C:\path\to\AxonCode\axoncode.exe"` のようにフルパスで起動してください。カレントディレクトリがワークスペースになります。パスは実際の環境に合わせて変更してください。

### 3. モデルを設定して開始

初回起動時にプロバイダーを選び、API キーを入力します。設定は `~/.axoncode/model.yaml` に保存され、後から `/config` で変更できます。例えば次のように依頼します。

```text
このプロジェクトの構成を説明し、ユーザー入力の処理箇所を探してください。
```

`/help` でヘルプを表示し、`/exit` で終了します。入力欄の `@` からプロジェクト内のファイルやディレクトリを選択できます。

## 使い方

### 操作モード

| モード | コマンド | 動作 |
| --- | --- | --- |
| レビュー | `/review` | 既定。ファイル書き込みとシェル実行前に確認 |
| 自動 | `/auto` | ツール呼び出しを自動実行 |
| 計画 | `/plan` | 書き込みとシェル実行を無効化し、読み取り専用で分析 |

`/sandbox` で `native`、`docker`、`off` を選択できます。既定の native は OS で利用可能な隔離機構を使い、対応機構がない場合はソフトウェアポリシーにフォールバックします。Docker イメージは `/sandbox docker <image>` で指定します。

### ブラウザーで使う

対話画面でモデルを設定した後、プロジェクトディレクトリで実行します。

```bash
axoncode web
```

ターミナルに表示されたトークン付き URL を開きます。停止は `Ctrl+C`。既定ではローカルのランダムポートで待ち受け、`/web-config` でアドレスとポートを変更できます。Web パネルはセッションとローカルツールを操作でき、通信は平文 HTTP です。URL を保護し、信頼できるネットワークでのみ公開してください。

通常の `axoncode` はターミナルと有効な Web パネルを起動し、タスクキュー、承認、セッションを共有します。`axoncode web` はターミナル画面なしで単独動作します。

### スクリプトで使う

モデル設定後、単発タスクを実行できます。

```bash
axoncode exec "このプロジェクトの構成を説明してください"
cat error.log | axoncode exec "このエラーログを分析してください"
```

`exec` は結果を標準出力に出します。**自動モードで動作し、ツール操作の確認は表示されません**。実行前にタスクとワークスペースを確認してください。独立した単発タスクとして動作し、他プロセスのセッションを引き継ぎません。

### モデルとセッション

| コマンド | 用途 |
| --- | --- |
| `/config` | プロバイダーと API キーを設定 |
| `/provider` | 設定済みプロバイダーを切り替え |
| `/model` | `/model flash` または `/model pro` で切り替え |
| `/reasoning` | flash / pro の推論パラメーターを個別に設定 |
| `/new` / `/sessions` | 会話の新規作成 / 切り替え |
| `/compact` | コンテキストを手動圧縮 |
| `/status` | ステータスバーを切り替え。`Ctrl+B` も使用可能 |
| `/lang` | インターフェースを中国語 / 英語に切り替え |

### タスクの編成

**Todo** は順序付きの進捗を表示し、**Plan DAG** は依存関係に従って独立したサブエージェントを並行実行します。繰り返す処理は Workflow に保存できます。

```text
/ultracode <説明>    workflow を生成・保存
/workflows           workflow 一覧を表示
/workflow <名前>     確認後に workflow を実行
```

Workflow は JavaScript で記述し、`.axoncode/workflows/` に保存できます。`/working-mode` で `karpathy`、`openspec`、`superpowers` の方法論を切り替えます。

## 設定と拡張

### モデル

初期設定は DeepSeek、Xiaomi MiMo、Kimi、Qwen、カスタムプロバイダーに対応します。`~/.axoncode/model.yaml` の flash と pro にそれぞれ `base_url`、`model`、`api_key`、`max_tokens`、`context_window` を指定でき、別々のプロバイダーも使えます。`/config` で設定したプロバイダーは `~/.axoncode/provider.yaml` に保存され、`/provider` で切り替えられます。

`/model` または Web の選択欄でモデルを指定します。新しい会話には直前の選択が適用され、既存の会話には個別の設定が残ります。初回と旧設定の `auto` では `flash` を使い、`pro` のみ設定されている場合は `pro` を使います。

### MCP と Skills

`/mcp-add`、`/mcp-list`、`/mcp-delete` で MCP サーバーを管理します。Skills はワークスペースの `.axoncode/skills/`、またはユーザーディレクトリの `~/.agents/skills/`、`~/.claude/skills/`、`~/.axoncode/skills/` に配置できます。`/skills` で検出済みのスキルを表示します。

### コードグラフと OCR

コードグラフは定義、参照、呼び出し元・先、実装、影響範囲を検索します。Go のほか TypeScript、JavaScript、Python、Java、Rust、C、C++、C# などに対応。インデックスはバックグラウンドで作成し、変更後は必要に応じて更新します。

組み込みコードグラフはエディターや言語サーバーなしで使用できます。`axoncode lsp doctor` で実行ファイルの検出結果を確認し、必要に応じて表示された環境変数に絶対パスを設定してください。

任意の LSP 連携には `gopls`、`typescript-language-server`（TypeScript が必要）、`pyright-langserver`、`rust-analyzer`、`clangd`、`jdtls`（Java）、`csharp-ls`（C#）、`intelephense`（PHP）、`vscode-html-language-server`、`vscode-css-language-server`（CSS / SCSS / Less）を PATH に追加します。ビルドツールが実行される場合があるため、信頼できるプロジェクトで使用してください。Docker モードでは無効です。

`CodeGraph` の `def` / `refs` に `path`、`line`、`name` または `column`（行と UTF-16 列は 1 始まり）を指定して位置を検索できます。`diagnostics` と `path` でファイルを診断します。通常は最初の LSP 問い合わせ後に編集時の診断が始まります。`AXONCODE_LSP=on` で最初の編集から診断し、`AXONCODE_LSP=off` で LSP を無効にできます。

ワークスペースごとに最大 4 サーバー（`AXONCODE_LSP_MAX_SERVERS`）を実行し、10 分間アイドル状態が続くと終了します（`AXONCODE_LSP_IDLE_TIMEOUT`、例 `90s`、`5m`）。上限に達すると、待機中の要求がないアイドルサーバーのうち、最後に使用してから最も時間が経ったものを優先して終了します。すべてのアイドルサーバーに要求があっても、先に待っている別のプロジェクトに枠を譲ります。すべて使用中なら待機します。起動失敗、切断、通信タイムアウトによる強制終了の後は同じサーバーとプロジェクトルートで 5 秒間再試行を待ちます。CodeGraph の `op=projects` で状態、待機数、再試行時刻を確認できます。

OCR は PaddleOCR で画像内の文字を抽出します。初回にモデルと辞書をダウンロードし、その後はオフラインで使用できます。ONNX Runtime も必要に応じてダウンロードされます。OCR は文字を抽出するもので、完全なマルチモーダル画像理解ではありません。

## データ保存

設定、API キー、MCP 設定、会話履歴、モデルキャッシュは `~/.axoncode/` に保存されます。セッションはワークスペースごとに保存され、復元用の完全な履歴と検索用のテキストログを含みます。長い会話は圧縮されます。設定ファイル内のキーを保護してください。

アンインストールするには実行ファイルを削除します。設定と履歴も削除する場合は、必要なデータをバックアップしてから `~/.axoncode/` を削除してください。

## 開発

PR では IDE や言語サーバーを使わずに `go test -short ./...` をオフラインで実行します。[LSP 実行テスト](.github/workflows/lsp.yml) は手動で起動できます。Linux amd64、Windows amd64、macOS arm64 で Go、Java、TypeScript を検証し、Linux amd64 では Rust、C、C++、C# も検証します。必須テストの未実行やスキップは失敗として扱い、クロスビルドの結果は別に報告します。

```bash
go test ./...
```

既定のビルドにはターミナルと Web が含まれます。`go build -tags no_tui .` でターミナル、`go build -tags no_web .` で Web を除外できます。

| ディレクトリ | 役割 |
| --- | --- |
| `agent/` | モデル通信、ツールループ、タスク管理 |
| `app/`、`cli/`、`tui/`、`web/` | アプリケーションコアと各インターフェース |
| `tools/`、`codegraph/`、`ocr/` | ツール、コードグラフ、ローカル OCR |
| `config/`、`session/` | モデル設定とセッションの永続化 |
| `mcp/`、`skill/`、`workflow/` | MCP、Skills、ワークフロー |

不具合や提案は [Issues](https://github.com/Lzcwbcgs/AxonCode/issues) へお寄せください。Pull Request も歓迎します。可能であれば OS、バージョン、再現手順、エラーを記載し、API キーなどの機密情報を除いてください。

## 謝辞とライセンス

AxonCode は itmisx の [deepx-code](https://github.com/itmisx/deepx-code) を基に、Windows 対応とターミナル UI の再設計を行った派生プロジェクトです。元の著作権表示は [LICENSE](LICENSE) に保持されています。

[MIT License](LICENSE) の下で公開されています。
