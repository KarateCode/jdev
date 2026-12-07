## Envoy AI Code Review · `develop`

> 🕒 Reviewed `2d0fb335` · 12/03/2026 · reviewer v1.1.0

### Findings

**1 higher priority · 0 lower priority · 2 already on develop**

### Higher priority (P1-P2)

**1. When a WWW catalog row has XF dates for only some coded buy windows, the import puts the whole catalog on booking deadlines with the legacy ship windows**

`P2` · Wrong money or data · `server/client-modules/wwwinc/lib/imports/catalog-import.js:126` · also breaks requirement 6

Buyers get the legacy ship start instead of window 1's BuyWindowXFDate1.

<details><summary>Evidence</summary>

- head/server/client-modules/wwwinc/lib/imports/catalog-import.js:124-132: `if (_.every(buyWindows, 'xfDate')) {...} else {...}`
- head/server/client-modules/wwwinc/lib/imports/catalog-import.js:365-376: legacy ship windows ignore buyWindowXfDate.

</details>

- [ ] <!--fp:f-1fee7e6fa946--> **False positive**
  <!--fp-note-start:f-1fee7e6fa946-->
  > _Notes (optional):_
  <!--fp-note-end:f-1fee7e6fa946-->
- [x] <!--ack:f-1fee7e6fa946--> **Dev Acknowledged**
  <!--ack-note-start:f-1fee7e6fa946-->
  > _Notes (optional):_
  <!--ack-note-end:f-1fee7e6fa946-->

<details><summary><b>Already on develop (1)</b>: real problems this PR did not cause</summary>

- **A typed run whose drop is missing exits with status 0** `server/tasks/core/background-job-runner.js:51`. ...

</details>

<details><summary><b>Checked and dismissed (1)</b>: reported, then rejected by the double check</summary>

- **not a bug**: The claimed crash does not happen. ...

</details>

<details><summary><b>Resolved since the last review (1)</b></summary>

- **Fixed**: previously reported issue now resolved. ...

</details>

<details><summary><b>Marked by developers (1)</b></summary>

**2. A developer who starts the typed WWW import with `--daemon` before any batch has arrived gets a red "can't run" message**

`P3` · Inconvenience · `server/tasks/core/background-job-runner.js:47`

The daemon should start and import a .DON batch when one arrives.

<details><summary>Evidence</summary>

- head/server/tasks/core/background-job-runner.js:47-51 returns on problems before reaching the while/daemon loop.

</details>

- [ ] <!--fp:f-b9be0dd62747--> **False positive**
- [x] <!--ack:f-b9be0dd62747--> **Dev Acknowledged**

</details>

---

<sub>Reviewed 28 changed files · reviewer v1.1.0</sub>

<!--ENVOY-AI-REVIEW-SECTION:findings-->
<!--ENVOY-AI-REVIEW-BRANCH:develop-->
