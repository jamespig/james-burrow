# 架構說明

本文件描述目前程式實際遵守的邊界、目錄用途與執行路徑。啟動步驟與環境變數見 `README.md`；任務流程見 `docs/harness.md`。HTTP 契約以 `api/openapi.yaml` 為準，改 API 時必須同步更新該檔。

## 遵守的規範

- **分層**：HTTP 路由、業務規則與資料存取分開。`cmd/` 只負責行程進入點；`internal/server` 組路由與健康檢查；`internal/registration` 處理註冊 HTTP 與業務；`internal/management` 與 `internal/identity` 提供白名單、角色與 Email 正規化；`internal/database` 只負責連線；SQL schema 只放在 `migrations/`。
- **API 契約**：對外行為以 OpenAPI 3.1（`api/openapi.yaml`）記載。公開註冊回應刻意不區分「信箱是否在白名單」或「是否已是會員」，避免洩漏帳號是否存在。
- **Migration**：使用 [goose](https://github.com/pressly/goose)。已套用的檔案不改寫；結構變更新增下一個編號檔。服務啟動不會自動跑 migration，必須先執行 `cmd/migrate`。
- **交易與權限**：建立會員必須在同一資料庫交易內呼叫 `management.RequireRegistration`，再寫入會員。公開 API 不接受呼叫端指定角色；資料庫預設角色為 `member`。最後一位啟用中的管理員不可被降為 member。白名單與角色維護沒有公開 HTTP，只透過 `cmd/burrow-admin`。
- **機密**：密碼、token、完整驗證 URL 與資料庫憑證不寫入版本控制、日誌、測試輸出或任務紀錄。驗證連結的 token 放在網址 fragment，不進伺服器 access log 的 query string。
- **寄信**：`internal/maildev` 只允許連本機測試 SMTP（Mailpit，`127.0.0.1:1025`）。這不是正式寄信能力，不可部署成對外郵件服務。
- **檢查**：完整檢查入口是 `./check.sh`。通過時印出 `GATE: PASS`。需要專用 `TEST_DATABASE_URL`；整合測試在該資料庫建立隨機 schema，結束後刪除。缺少該變數時 gate 失敗，避免整合測試被跳過卻被當成全部通過。GitHub Actions（`.github/workflows/ci.yml`）執行同一支腳本。
- **本機交接**：`CONTEXT.md` 與 `STATE.md` 不進 Git。共享決策寫在 Linear 或版控文件。

目前尚未實作密碼登入、session API、正式郵件、註冊防濫用與清理排程。`users`、`sessions`、`refresh_tokens`、`email_tokens`、`google_identities` 等表已在初始 migration 建立，但沒有對應的登入程式。

## 目錄與檔案用途

| 路徑 | 用途 |
| --- | --- |
| `cmd/server` | HTTP API 行程。讀設定、開資料庫、掛上註冊與本機驗證頁、監聽 `PORT`（預設 8080）。 |
| `cmd/migrate` | 以 goose 對 `DATABASE_URL` 套用 `migrations/`。 |
| `cmd/burrow-admin` | 維運 CLI：白名單增刪列、會員角色設定。無 HTTP。 |
| `cmd/cleanup-registrations` | 刪除已到期的 `pending_registrations`。每批最多 500 筆，單次最多 50,000 筆。不排程。 |
| `internal/config` | 讀 `PORT`、`DATABASE_URL`。 |
| `internal/database` | 建立 PostgreSQL 連線池，並在啟動時確認可連線。 |
| `internal/server` | `GET /health`、`GET /ready`、`GET /verify-email`，並掛上註冊路由。 |
| `internal/registration` | 註冊、重寄、完成驗證的業務與 HTTP。完成前只寫 `pending_registrations`，不建會員。 |
| `internal/management` | 白名單檢查、角色指派與並行用的交易鎖規則。 |
| `internal/identity` | Email 去前後空白並轉小寫；不移除句點或 `+`。 |
| `internal/maildev` | 本機 SMTP 寄驗證信。 |
| `internal/cmd/testgate` | 解析 `go test -json` 輸出，要求關鍵整合測試實際 pass，skip 或消失即讓 gate 失敗。 |
| `migrations/` | `00001` 會員與認證相關表、`00002` 待註冊、`00003` 到期時間索引。 |
| `api/openapi.yaml` | HTTP 契約。 |
| `compose.yaml` | 本機 PostgreSQL；`dev-mail` profile 才啟動 Mailpit。 |
| `check.sh` | 格式、`go vet`、建置、測試 gate。 |
| `docs/harness.md` | 任務如何開始、檢查與交接。 |
| `docs/review-checklist.md` | 高影響變更的審查提示，本身不會自動執行。 |
| `AGENTS.md` | 給後續開發 session 的入口。 |

## 行程怎麼跑

```text
環境變數 PORT、DATABASE_URL
        │
        ▼
cmd/server ── config.Load ── database.Open（連線失敗則行程結束）
        │
        ▼
server.NewHandler
   ├─ GET  /health          行程存活，不查資料庫
   ├─ GET  /ready           2 秒內 ping PostgreSQL
   ├─ GET  /verify-email    本機 HTML，讀 fragment 中的 token
   ├─ POST /auth/register
   ├─ POST /auth/email/resend
   └─ POST /auth/email/verify
        │
        ▼
SIGINT / SIGTERM → 最多 10 秒關閉 HTTP
```

另外三個行程不聽 HTTP，都只使用 `DATABASE_URL`：

- `go run ./cmd/migrate up`：套用尚未執行的 migration。
- `go run ./cmd/burrow-admin …`：改白名單或角色。
- `go run ./cmd/cleanup-registrations`：清已到期的待註冊列。

## 註冊執行路徑

1. 維運者先用 `burrow-admin allowlist add` 將信箱放入 `registration_allowlist`。
2. 客戶端 `POST /auth/register`，JSON 只有 `email`。服務正規化信箱；若可註冊，在 `pending_registrations` 寫入 token 雜湊（同一信箱一筆），並經本機 SMTP 寄出連結。連結 24 小時有效。回應為通用的 202，不說明該信箱是否合格。
3. 收件者開啟 `http://localhost:<PORT>/verify-email#…`。頁面用 JavaScript 讀 fragment、清掉網址中的 token，再收集名稱與密碼。
4. 瀏覽器 `POST /auth/email/verify`，帶 token、`display_name`（1–100 字元）與密碼（12–1024 UTF-8 bytes）。服務在單一交易內再次確認白名單、消耗該連結，並建立已驗證的 `users`（角色 `member`）與 `password_credentials`。不建立 session，也不自動登入。既有會員不會被合併或覆寫。
5. `POST /auth/email/resend` 對同一信箱 5 分鐘內不寄新信；成功重寄會取代舊連結。寄信失敗不會把舊連結加回去。
6. 過期列留在表中，直到有人執行 `cleanup-registrations`。清理不刪會員、白名單或尚未到期的連結。

白名單移除不會停用或刪除既有會員。直接改 SQL 可以繞過 `burrow-admin` 的鎖與「最後一位管理員」規則。
