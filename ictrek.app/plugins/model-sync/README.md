# Model sync

Pi Roam 1.12.0 · Colima ARM64 · personal development only.

Open Coding → Settings → Global → Model sync as the machine owner. Check endpoints, then Preview public catalog. Confirm the selected IDs, dynamic routing and standard form configuration before applying. The optional six-hour schedule runs on the server. Check endpoints again for the result. Pause stops future work. Unbind removes tracking, keeping imported models and the original login. Neither action cancels a commit in progress.

Only anonymous GET http://host.docker.internal:3425/v1/models is supported, pinned to the local Colima address 192.168.5.2. No inference, provider credentials, custom headers, proxy, redirects or alternative hosts. A public listing does not imply permission to use a model. No new public HTTP API. See the development guide for installation and limits.

Use **Sync now** once after upgrading to populate reasoning levels on the selected models. Preview shows the levels that Magpie advertises. Pi displays `none` as `off`. Missing or conflicting lists leave existing mappings alone. An explicit manual mapping takes precedence. The upgrade migrates the plugin's local plans to schema 2 and preserves selections and schedules. Older plugin versions cannot open the upgraded store.
