# Hone

A Next.js coding-practice website with a TypeScript frontend and API, plus a Go judge.
Problems, grading cases, and submissions live in Neon; drafts and stars stay in the browser.

## How it works

- **Practice platform.** Problems come in decks for Python (with NumPy, pandas, and PyTorch
  helpers) and web development with Express. Run grades the first example; Submit grades every
  case. Drafts and stars save in the browser, and only an accepted submission marks a problem
  solved. The graders live in `judge/graders/`: `grade.py` for Python, and `grade.mjs` for
  Express code, tested against an in-memory Postgres.
- **Execution service.** The website calls the Go judge over gRPC (`proto/judge.proto`,
  `judge/main.go`). Every grading runs in a fresh Docker container with no network, a read-only
  filesystem, no capabilities, 1 GiB of memory, 2 CPUs, and 256 processes. After 20 seconds
  the judge kills and removes it (`judge/sandbox.go`). Stop cancels a queued or running
  submission, and a Run stops when its request is canceled (`judge/main.go`).
- **Durable queue.** Submit stores the job in Postgres before answering, keyed by a UUID the
  browser reuses on every retry (`src/client/useRunner.ts`). `INSERT … ON CONFLICT DO NOTHING`
  makes those retries idempotent (`judge/db.go`). Two execution slots claim jobs with
  `FOR UPDATE SKIP LOCKED` under a 60-second lease and an owner token. If a judge dies, its
  job is claimed again once the lease expires, and the old owner's result is rejected. A
  finished job and its saved submission are written in one transaction. A job interrupted
  twice fails instead of looping, and leftover containers are removed at startup.

## Project layout

TypeScript imports use `@/` for `src/` and `./` for files in the same directory.

- `src/app/`: Next.js pages: `page.tsx` is the problem list (`/`), and
  `problems/[id]/page.tsx` is a problem. `api/[...path]/route.ts` hands every `/api` request to
  `server/router.ts`.
- `src/components/`: React components built with Mantine. `AppProvider.tsx` uses SWR to cache
  the catalog and refresh progress on navigation and after submissions.
- `src/client/`: `api.ts` fetches data, `useRunner.ts` handles Run, Submit, and Stop, and
  `theme.ts` defines the Mantine theme.
- `src/shared.ts`: the types both sides use.
- `src/server/`: the backend.
  - `router.ts`: every endpoint (a Hono router), with its request checks, Zod schemas, and
    error responses.
  - `db.ts`: the database pool and all the SQL.
  - `judge.ts`: the Go judge's gRPC client. `judge_pb.ts` is generated from `judge.proto`.
- `proto/` holds the RPC contract shared by the website and the Go judge.
  - `judge.proto` defines the service and its messages.
  - `buf.web.yaml` and `buf.go.yaml` generate the TypeScript and Go bindings separately.
- `judge/`: the Go gRPC judge.
  - `main.go`: starts the judge and answers its four gRPC calls (Run, Submit, GetJob,
    CancelJob).
  - `queue.go` manages execution slots, claims, cancellation and retry decisions.
  - `grading.go` checks grading configurations, runs the grader and determines the verdict.
  - `db.go` stores jobs, results and submission history in Postgres.
  - `sandbox.go`: runs each grading in a fresh, locked-down Docker container.
  - `graders/`: the two grader images (`python.Dockerfile` with `grade.py`,
    `javascript.Dockerfile` with `grade.mjs`).
  - `deploy/`: the VM's systemd unit and Caddyfile.

Names: a *problem* is one coding question; the *catalog* is every deck and problem;
*progress* is your solved problems and past submissions (only an accepted submission marks a
problem solved); a *run* checks the first example; a *submission* is graded on every case and
saved.

## Run locally

Requires Node.js 22.12+ and a private `.env` with `POSTGRES_URL`, `JUDGE_URL`, and
`JUDGE_TOKEN`. Use [.env.example](.env.example) as the template.

```sh
npm install
npm run dev
```

Open [localhost:5173](http://127.0.0.1:5173). For a built version, run
`npm run build` followed by `npm start`.

Both websites use the same Go judge, on its VM (see [Judge VM](#judge-vm)). Submissions
live in Neon and save history and progress together.

`npm run dev` and `npm run build` generate `src/server/judge_pb.ts` before starting Next.js.
Run `npm run check` to check formatting and build the website. The web build needs only Node.js.

`npm run judge:check` and `npm run judge:build-linux` generate `judge.pb.go` and
`judge.connect.go` before running Go vet or building the VM binary. These commands require
Go 1.27+ on your PATH. Run `npm run judge:generate` to refresh both languages after editing
`proto/judge.proto`. Run `npm run judge:images` to rebuild the Docker grading images.

## Vercel

Use the **Next.js** framework preset with default build/output settings.
Keep **Vercel Authentication → All Deployments** enabled: the app has no sign-in of its own
and keeps one person's progress. Set these variables in Production only:

- `POSTGRES_URL`: the existing Neon connection.
- `JUDGE_URL`: the judge's HTTPS address, the same one used locally.
- `JUDGE_TOKEN`: the same private token configured on the judge.

The website calls the judge with gRPC over HTTPS. A job whose judge stops is retried once
its 60-second lease expires. Preview deployments have none of these variables, so they cannot
reach the database or the judge.

## Judge VM

The judge runs on one always-on Linux VM with Docker. Caddy, on the same VM, terminates HTTPS
and forwards gRPC to the judge, which listens only on `127.0.0.1:8080`.

1. Create an Ubuntu 24.04 x86-64 VM with at least 4 GB of RAM (two 1 GiB grading slots plus
   Docker). Point a DNS name such as `judge.example.com` at it, and allow only ports 22, 80,
   and 443 in its firewall.
2. On the VM, install Docker and Caddy, and add a user for the judge:
   ```sh
   curl -fsSL https://get.docker.com | sudo sh
   sudo apt-get install -y caddy
   sudo useradd --system --no-create-home judge
   ```
3. From this repo, send the grader images, the judge binary, and the two deploy files:
   ```sh
   npm run judge:images && npm run judge:build-linux
   docker save cp-practice-python:3 coding-practice-js:5 | ssh you@VM sudo docker load
   scp build/judge-linux-amd64 judge/deploy/* you@VM:
   ```
4. On the VM, install them. Put your judge's DNS name in the Caddyfile, and `POSTGRES_URL` and
   `JUDGE_TOKEN` in the environment file:
   ```sh
   sudo install -m 755 judge-linux-amd64 /usr/local/bin/code-practice-judge
   sudo install -m 644 code-practice-judge.service /etc/systemd/system/
   sudo install -m 644 Caddyfile /etc/caddy/Caddyfile && sudoedit /etc/caddy/Caddyfile
   sudo mkdir -p /etc/code-practice && sudoedit /etc/code-practice/judge.env
   sudo chmod 600 /etc/code-practice/judge.env
   sudo systemctl daemon-reload && sudo systemctl enable --now code-practice-judge
   sudo systemctl reload caddy
   ```
5. `journalctl -u code-practice-judge` should show "Judge listening on 127.0.0.1:8080". Then set
   `JUDGE_URL=https://judge.example.com` in `.env` and in Vercel.

To update the judge, repeat steps 3 and 4 for what changed, then
`sudo systemctl restart code-practice-judge`. Queued submissions wait in Neon meanwhile.

The schema lives in Neon, and database changes are applied by hand; starting or deploying the
website doesn't change it. Never commit credentials.

### Upgrading the judge service

Both sides use `hone.v1.JudgeService` by default. Leave `JUDGE_LEGACY_SERVICE` unset for new installs.
When upgrading an existing deployment, use the previous package name from the deployed
`judge.proto` followed by `.JudgeService` as the temporary value.

1. Set `JUDGE_LEGACY_SERVICE` in the VM's `judge.env` and deploy the new judge first.
   It accepts both service names with the same authentication.
2. Deploy the website with the variable unset. Verify Run and Submit.
3. Once all clients have switched, remove the variable from the VM and restart the judge.

If the new website must talk to an older judge, set the same variable on the website
to send requests to the previous service until the VM is upgraded.
