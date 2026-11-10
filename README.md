# James Burrow

Go 會員驗證後端：本階段提供 HTTP 服務、PostgreSQL 連線與 migration；會員及登入 API 尚未實作。

## 需求

- Go 1.25；Docker 與 Docker Compose，且 Docker daemon 已啟動。

## 本機啟動

以下指令在專案根目錄執行：

```sh
cp .env.example .env
docker volume create james-burrow_postgres_data
docker compose up -d --wait
```

`.env` 供 Compose 使用且不提交，資料庫預設只綁定 `127.0.0.1:54329`。API 與 migration 使用獨立的 `DATABASE_URL` 環境變數；以下只適用未修改 `.env.example` 的本機設定（若帳密包含特殊字元，URL 中須編碼）：

```sh
export DATABASE_URL='postgres://burrow:burrow-local-only@127.0.0.1:54329/burrow?sslmode=disable'
go run ./cmd/migrate up
go run ./cmd/server
```

修改 `.env` 的帳密或 port 時，也需同步修改 `DATABASE_URL`。本機示例密碼及 `sslmode=disable` 不適合正式環境。服務啟動時會驗證資料庫可連線；不會自動執行 migration。

另開終端驗證：

```sh
curl -i http://localhost:8080/health
curl -i http://localhost:8080/ready
go test ./...
```

`/health` 檢查 HTTP 存活，不檢查資料庫；`/ready` 會檢查 PostgreSQL 是否可連線。API 規格見 `api/openapi.yaml`。`PORT` 預設 8080，可在執行 API 時設定。

Migration 以 goose 執行並記錄版本；使用 `go run ./cmd/migrate up` 只會套用尚未執行的 migration。現有 migration 不應在已部署後修改；另加新檔案。正式環境應先評估備份及執行方式。

整合測試需設定測試專用資料庫 URL：`TEST_DATABASE_URL="$DATABASE_URL" go test ./internal/database -run Integration -v`。測試會建立獨立的隨機 schema，結束後刪除該 schema；不要指向正式環境。

停止 API 按 Ctrl-C；停止資料庫執行 `docker compose down`。資料保存在外部 Docker volume `james-burrow_postgres_data`，舊 volume 副本仍需人工管理。不要刪除 volume，除非確定不再需要其資料。

Go module 路徑為 `github.com/jamespig/james-burrow`。

## 開發檢查與 CI

`./check.sh` 是本機和 GitHub Actions 使用的完整檢查入口，依序檢查 Go 格式、`go vet`、建置，以及單元與 PostgreSQL 整合測試。所有步驟通過才會印出 `GATE: PASS`；測試不使用 Go 的結果快取。

完整檢查需要 **專用測試資料庫**。測試會在指定資料庫中建立隨機 schema，最後刪除該 schema；不要使用正式資料庫。以預設本機 PostgreSQL 設定為例，先建立專用測試資料庫（只需建立一次）：

```sh
docker compose exec -T postgres sh -c 'createdb -U "$POSTGRES_USER" burrow_test'
```

然後執行：

```sh
export TEST_DATABASE_URL='postgres://burrow:burrow-local-only@127.0.0.1:54329/burrow_test?sslmode=disable'
./check.sh
```

如果已修改本機 PostgreSQL 帳密或 port，請相應修改 URL。缺少 `TEST_DATABASE_URL` 時完整檢查會失敗，避免整合測試被跳過而誤以為全部通過。平常也可以單獨執行 `go test ./...`，但沒有設定 `TEST_DATABASE_URL` 時資料庫整合測試會跳過，不能取代完整檢查。

`.github/workflows/ci.yml` 於 push、pull request 或手動觸發時，以獨立的 PostgreSQL 服務執行相同的 `./check.sh`。GitHub repository 建立並推送後，才能實際驗證遠端 workflow。
