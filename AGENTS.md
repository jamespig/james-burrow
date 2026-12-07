# James Burrow：工作指引

## 先看哪裡
- 專案啟動、管理工具：`README.md`；架構、分層與執行路徑：`docs/architecture.md`；API 合約：`api/openapi.yaml`。
- 工作流程與安全邊界：`docs/harness.md`、`docs/review-checklist.md`；任務範本：`docs/tasks/TEMPLATE.md`。
- 本機交接：`STATE.md`；本機任務合約：`CONTEXT.md`（兩者未納入 Git，缺少時從 Linear／範本建立）。
- 資料庫結構：`migrations/`；Go 程式與測試：`cmd/`、`internal/`。

## 工作方式
- 先確認任務目標、範圍和可驗收條件，記在任務合約或明確連結的 Linear 單；繼續既有工作時先讀本機 `STATE.md`（若存在），否則查 Linear 和 Git。
- 保留既有未提交變更；切換分支、提交或處理他人資料前先確認範圍。
- 保持 HTTP、業務規則與資料存取邊界；改 API 時同步更新 OpenAPI。
- 已套用的 migration 不改寫；新增 migration，並以隔離測試資料庫驗證。
- 不將密碼、token、完整驗證 URL 或資料庫憑證寫入版本控制、日誌、測試輸出與任務紀錄。
- 寄信目前僅限本機測試 SMTP；不可把測試寄信實作當成正式寄信能力。
- 執行 `./check.sh`，只在成功印出 `GATE: PASS` 後聲稱完整檢查通過；如無法執行，記錄原因及未驗證範圍。
- 對照任務驗收條件與測試證據審查差異；需要獨立審查時依可用權限安排，不把自評當成獨立審查。
- 結束時更新本機 `STATE.md` 的進度與下一步；重要決策及共享驗收證據同步寫入 Linear 或版控文件，不填入機密或虛構結果。
