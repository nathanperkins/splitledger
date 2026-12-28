# Share Receipts to SplitLedger

Send receipt photos (JPEG, PNG, WebP) and PDFs straight from your phone's Share Sheet into **Scan Receipt**.

## Android (PWA Web Share Target)

No API token is required on Android.

1. Open SplitLedger in Chrome and tap **Menu → Add to Home screen / Install app**.
2. Open any receipt photo in Google Photos or PDF in Files/Gmail/Chrome.
3. Tap **Share → SplitLedger**.
4. SplitLedger stores the shared file(s) locally in your browser's Service Worker handoff store (IndexedDB, auto-expiring after 15 minutes), redirects to `/?share_id=…`, and opens **Scan Receipt** automatically (surviving sign-in if you weren't signed in yet).

If you belong to multiple groups, SplitLedger shows a **Target group** selector before scanning so you pick the right group first.

## iPhone (Apple Shortcuts)

iOS Safari does not support PWA `share_target`, so iPhone uses a 4-action Apple Shortcut backed by a personal, revocable, **write-only** receipt intake token.

### 1. Generate a personal intake token

1. Open SplitLedger and choose **Menu → Share Receipts**.
2. Copy the **Upload URL** (`https://<your-host>/api/receipt-intake`).
3. Tap **Generate Token** and copy the token immediately (it starts with `sl_intake_` and is shown **only once**).

### 2. Create the 4-action Shortcut

Open the **Shortcuts** app → tap **+** and add these 4 steps:

1. Enable **Show in Share Sheet** and configure **Receive**: **Images** and **PDFs** from **Share Sheet**.
2. **Get Contents of URL**
   - URL: `https://<your-host>/api/receipt-intake`
   - Method: `POST`
   - Headers: `Authorization` = `Bearer <your sl_intake_ token>`
   - Request Body: `Form`
   - Add field: **File**, key `files`, value **Shortcut Input**
3. **Get Dictionary Value**
   - Get **Value** for key `open_url` in **Contents of URL**
4. **Open URLs**
   - URLs: **Dictionary Value**

> **Tip:** To send multiple photos or PDFs in one share, tap all of them in Photos/Files before tapping **Share → SplitLedger Receipt**. SplitLedger opens the multi-file staging picker so you can choose **One multi-page receipt** or **Separate receipts (queue)**.

### Security & privacy

- Tokens are stored only as SHA-256 hashes in SQLite; the plaintext token is never stored or logged.
- Tokens are **write-only** and scoped strictly to `POST /api/receipt-intake` — they cannot read, create, edit, or delete expenses, groups, or attachments (all other `/api/*` endpoints return `401`).
- Uploaded files are staged privately outside `/api/attachments/*` for **30 minutes** and automatically deleted when scanned, discarded, or swept by background GC.
- You can **Rotate** or **Revoke** your token anytime from **Menu → Share Receipts**.
