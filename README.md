# James Burrow

Go 會員驗證後端：提供本機 Email 註冊、信箱驗證、密碼登入及 PostgreSQL migration。提供 refresh 輪替與登出。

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
# 僅供本機使用；每個環境均應產生獨立隨機金鑰。
export JWT_KEY_ID=local-1
export JWT_KEY=$(openssl rand -base64 32 | tr '+/' '-_' | tr -d '=\n')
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

## 註冊白名單與角色維護

`burrow-admin` 是由有資料庫權限的維運者執行的命令列工具，沒有公開 HTTP 入口。使用前請確認 `DATABASE_URL` 指向正確的環境，並已執行 migration；正式環境需要透過部署平台提供受限的資料庫憑證與操作紀錄。不要將憑證放進指令參數、Git 或日誌。

```sh
go run ./cmd/burrow-admin allowlist add 'tester@example.com'
go run ./cmd/burrow-admin allowlist list
go run ./cmd/burrow-admin allowlist remove 'tester@example.com'
go run ./cmd/burrow-admin role set 'member@example.com' admin
go run ./cmd/burrow-admin role set 'admin@example.com' member
```

輸入 Email 會去除前後空白並轉小寫，不會移除句點或 `+` 標記。新增已存在或移除不存在的白名單項目會回報現狀；移除白名單不會停用或刪除既有會員。角色只能指派給已存在的會員；將最後一位啟用中的管理員降為 member 會被拒絕。角色工具使用資料庫交易鎖協調並行操作，未來其他角色／帳號停用寫入流程也必須採用一致的鎖與規則；直接修改 SQL 可以繞過工具規則。

Email 註冊程式必須在**同一資料庫交易**呼叫 `management.RequireRegistration` 後再新增會員，才能正確檢查白名單並避免與移除操作競爭；資料庫的會員預設角色為 `member`，公開 API 不應接受可自行指定的角色。

## 本機 Email 註冊（開發中）

啟動本機測試收件服務：`docker compose --profile dev-mail up -d mailpit`；收件畫面為 `http://127.0.0.1:8025`。目前寄信程式只允許連接本機測試 SMTP，不支援正式環境或真實寄信。

先用 `burrow-admin` 將測試 Email 加入白名單，再呼叫 `POST /auth/register`，JSON 只需 `email`。在本機收件匣開啟驗證連結，填入名稱和密碼後提交，才會建立已驗證的會員及密碼。密碼限制為 12–1024 UTF-8 bytes，名稱上限 100 字元；不會自動登入。連結 token 放在網址 fragment，頁面載入後會清除網址中的 token，並在提交表單時將 token 和資料送到 `POST /auth/email/verify`。不要在記錄或公開場合貼上 token、密碼或完整驗證連結。

重寄使用 `POST /auth/email/resend`，提供 `email`；相同信箱 5 分鐘內不會寄出新信。連結有效 24 小時，重寄會取代舊連結。寄信失敗時不會恢復舊連結，請稍後重寄；同一信箱最多保留一筆待註冊資料；過期後可透過下方維運指令清理。完成註冊時會再次確認白名單，既有會員不會被合併或覆寫；舊版流程留下的未驗證會員也不會自動轉換，需要維運者個別處理。正式郵件服務、註冊防濫用與清理排程尚待完成或確認，不應部署至公開環境。

啟動 `dev-mail` profile 的 Mailpit 後，可額外驗證本機 SMTP 寄信及完整驗證 API 流程（使用測試資料庫與獨立 schema）：

```sh
MAILPIT_E2E=1 go test ./internal/server -run '^TestIntegrationMailpitDelivery$' -v
```

此測試需要先設定 `TEST_DATABASE_URL`，並使用本機 Mailpit 的預設連接埠；一般 CI 不依賴 Mailpit，因此需另行執行。

## 清理過期待註冊資料

驗證連結超過 24 小時即無效；清理工作僅刪除 `pending_registrations` 中已到期的紀錄，不刪除會員、白名單或尚未到期的連結。使用者可在清理後重新申請註冊。先確認 `DATABASE_URL` 指向預期環境並已執行所有 migration，再執行：

```sh
go run ./cmd/cleanup-registrations
```

指令每批最多清理 500 筆，單次最多處理 50,000 筆；到達上限時會以非零狀態結束，應再次執行。其他交易鎖住的紀錄會略過，留給下次執行處理。每次輸出清理數量，不輸出 Email 或 token。指令本身不會自動執行：本機需手動執行；部署 Cloud Run 後，可規劃以 Cloud Run Job 和排程器定期執行，並設定失敗重試與監控。目前尚未建立 job 或排程。舊版流程產生的未驗證 `users` 不屬於此清理範圍。

## 密碼登入與簽章金鑰

伺服器需要 `JWT_KEY_ID` 與 `JWT_KEY`；後者是至少 32 bytes 隨機值的無 padding base64url 編碼。可依本機啟動範例產生；勿將金鑰寫入 Git 或日誌。不同環境使用不同金鑰。選用的 `JWT_OLD_KEY_ID` 與 `JWT_OLD_KEY` 必須一起設定，且 ID 與目前金鑰不同；舊金鑰只用來驗證。輪替第一階段將新金鑰設為舊驗證金鑰，讓所有實例先認得它，並繼續用現有金鑰簽發；第二階段交換目前與舊金鑰的設定，逐步切換所有實例使用新金鑰簽發；最後等最後一個實例停止用舊金鑰簽發後至少 15 分鐘及時鐘誤差，再移除舊驗證金鑰。金鑰外洩時立即停止信任該金鑰。正式環境使用 Secret Manager 並限制讀取權限。

呼叫 `POST /auth/login` 提供 `email` 與 `password`，成功回傳 access token、CSRF token 與 session 到期時間，refresh token 則放在 host-only、Secure、HttpOnly、SameSite=Strict 的 `__Host-refresh` Cookie。瀏覽器驗證端點必須提供符合 `ADMIN_ORIGIN` 的 Origin，預設為 `https://admin.jamespig.com`；本機開發可明確設定 loopback HTTP origin。受保護請求以 Bearer access token 驗證。頁面重載後由 `GET /auth/csrf` 取得 CSRF 值；`POST /auth/refresh`、`POST /auth/logout`、`POST /auth/logout-all` 須附帶 `X-CSRF-Token` 與正確 Origin。Cookie 的 `/api` 路徑代理需去除前綴且保留 Origin 與 Set-Cookie。重新啟動服務時應沿用同一把本機金鑰，否則舊 access token 會失效。登入限流、Vue 多分頁協調和代理部署尚待後續工作，公開部署前須完成。

## 第一位管理員與密碼恢復（本機驗證中）

`burrow-admin bootstrap <email>` 建立第一位管理員；只在沒有任何 admin（包含停用者）且 Email 尚不存在時成功。`burrow-admin recover-password <email>` 僅重設已有密碼的啟用中管理員，並在同一交易撤銷其 session 與未使用的密碼重設憑證。這些指令需要能讀入且不回顯的互動終端，顯示資料庫名稱、資料庫伺服器地址與帳號供核對；確認目標後輸入 YES，再輸入兩次密碼。密碼不要放入參數、檔案、環境變數、日誌或自動化輸出。建立的顯示名稱預設為 Administrator。

資料庫識別資訊需與獨立確認的部署資訊核對；地址可能是代理或 socket，不能單獨作環境身分證明。執行權限由雲端 IAM、資料庫權限、網路隔離及稽核落實，且維運帳號應具備 MFA。CLI 不會驗證操作人身分或自行提供稽核。正式上線前須於隔離線上環境驗證安全輸入、權限與稽核，Cloud Run 的輸入方式尚未確定。受入侵時除重設密碼外，應檢查 session、角色、登入方式和雲端憑證；雲端帳號無法登入時須先恢復雲端帳號。Email 自助重設尚未實作。未來 refresh 實作必須先鎖定會員列再鎖 session 並檢查撤銷，並測試與恢復並行，避免舊 token 復活。

refresh 成功即標記舊 token 已使用；偵測舊 token 重用會撤銷整個 session。前端須序列化同一瀏覽器各分頁的 refresh；取得鎖後重新讀取 CSRF，再發送請求。回應遺失或結果不確定時不得盲目重試舊 token，應要求重新登入。refresh 不延長固定 session 的期限。保留已用 token 的雜湊至少至該 session 到期以支援重用偵測，可執行 `go run ./cmd/cleanup-refresh` 手動清理已到期 session 的 token 雜湊；每批最多 500 筆、每次最多 50,000 筆，跳過鎖定中的紀錄並在下次處理。指令保留 session 列，不會清理未到期 session 的紀錄，也不自動排程。排程及監控待部署階段建立。
