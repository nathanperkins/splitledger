# Share Receipts to SplitLedger

Send receipt photos (JPEG, PNG, WebP) and PDFs straight from your phone's Share Sheet into **Scan Receipt**.

## Android (PWA Web Share Target)

No API token is required on Android.

1. Open SplitLedger in Chrome and tap **Menu → Add to Home screen / Install app**.
2. Open any receipt photo in Google Photos or PDF in Files/Gmail/Chrome.
3. Tap **Share → SplitLedger**.
4. SplitLedger stores the shared file(s) locally in your browser's Service Worker handoff store (IndexedDB, auto-expiring after 15 minutes), redirects to `/?share_id=…`, and opens **Scan Receipt** automatically (surviving sign-in if you weren't signed in yet).

If you belong to multiple groups, SplitLedger shows a **Target group** selector before scanning so you pick the right group first.
