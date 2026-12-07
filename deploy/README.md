# 正式後端部署

推送 `jam-12-articles-api` 會觸發 GitHub Actions。Go gate 通過後，workflow 建立容器映像、以提交識別 tag 上傳至 Artifact Registry，並以映像 digest 更新 `james-admin-production` 的 Cloud Run `james-api`。部署只更新映像，保留既有服務身分、密鑰、環境變數、IAM 和縮放設定。

GitHub Actions 透過受限於此 repository 與正式分支的 Google Workload Identity Federation 驗證，不儲存長期 Google 金鑰。repository variables `GCP_WORKLOAD_IDENTITY_PROVIDER` 和 `GCP_DEPLOY_SERVICE_ACCOUNT` 指向正式部署身分。建置及部署可能產生費用。

部署不會執行資料庫 migration。變更 schema 前需審查相容性、備份和回復方式，透過受控操作明確執行 migration；程式回滾不會自動回滾資料庫。
