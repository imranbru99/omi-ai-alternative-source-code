<p align="center"><img src="web/static/icon.svg" width="72" alt="Aforesaid logo"></p>
<h1 align="center">Aforesaid: Omi AI alternative in Go</h1>
<p align="center">A self-hosted server that turns conversations into transcripts, tasks and memories, and passes on only what you allow.<br>Full source code: public site, web recorder, device protocol, extensions, team roles, billing, support desk and admin.</p>

![A finished conversation with its card](docs/screenshots/talk.jpg)

## What it does

Open the recorder, tell everyone, and talk. Sentences appear while you speak. When the conversation falls silent it ends by itself, and a card shows what was said, what you promised and what is worth remembering.

- **Four ways in**: browser microphone, typed or pasted text, an uploaded recording, or a device through a documented protocol
- **Speakers** with the names you give them
- **A card per conversation**: main points, tasks and memories, each linked to the exact sentence. Tasks and memories are kept only after you agree
- **Search** across sentences, tasks and memories
- **Extensions** as signed web requests with narrow rights such as “tasks only”, with a test button, retries and a delivery log
- **Export and deletion**: everything as ZIP, one conversation as text, Markdown or JSON, or delete it all
- **Works without any AI service**: typed and pasted conversations, tasks by rules, search, extensions and export. The app says what is missing

## Recording people

Recording touches other people, so the rules are part of the program:

- Recording starts only by a visible action, after you confirm that everyone was told. Announcement texts are ready to show or read out
- A red sign stays on every page while a microphone or device is on
- Pause at any time, or press **Forget the last five minutes**: text, sound, search entries and waiting messages are deleted
- Extensions receive content only when you marked that everyone agreed, unless you decide otherwise for one extension
- Sound is not kept by default. When you keep it, it is stored encrypted and deleted after the number of days you set
- Nobody is identified by voice, and there is no hidden recording

**Laws differ by country and state.** In many places everyone must agree before a conversation is recorded. The app helps you ask, but it cannot make a recording lawful.

## Screenshots

| Live conversation | Tasks |
| --- | --- |
| ![Live conversation with recording sign](docs/screenshots/live.jpg) | ![Tasks waiting for a decision](docs/screenshots/tasks.jpg) |

| Extension with rights and log | Search |
| --- | --- |
| ![Extension](docs/screenshots/extension.jpg) | ![Search](docs/screenshots/search.jpg) |

| Public site | Mobile |
| --- | --- |
| ![Home page](docs/screenshots/home.jpg) | <img src="docs/screenshots/mobile.jpg" width="260" alt="Conversation on a phone"> |

The conversations in the demo workspace are invented.

## Try a device without hardware

Create a device key under **Devices**, then let the simulator speak:

```bash
go run ./cmd/simulator -server http://127.0.0.1:8080 -key dk_... -text examples/conversation.txt
```

With `-wav recording.wav` it streams sound instead, which needs a speech service. The protocol is plain HTTP and is described under `/docs` in the running app.

## Write an extension

An extension is any program that accepts a signed POST request. The included example checks the signature, writes the tasks you keep to a text file, and deletes them when you do:

```bash
WEBHOOK_SECRET=whsec_... go run ./cmd/example-extension -addr 127.0.0.1:9000 -file tasks.md
```

To connect an address on your own machine, start the server with `ALLOW_PRIVATE_NETWORK=true`.

## Connecting a speech service

Aforesaid sends sound to any server with an OpenAI-compatible `/audio/transcriptions` address. Set `SPEECH_BASE_URL`, `SPEECH_MODEL` and `SPEECH_API_KEY` for the whole server, or connect one per workspace under **Speech service**. Silence is not sent.

## API example

```bash
curl -X POST http://127.0.0.1:8080/api/v1/talks \
  -H "Authorization: Bearer $API_KEY" \
  -d '{"title": "Roof repair", "everyone_agreed": true, "text": "Nora: I will call the roofer on Monday.\nJan: Thank you."}'
```

## Business features in every workspace

| Area | What is included |
| --- | --- |
| Public site | Home, features, pricing, about, FAQ, blog, contact, status, API docs, terms, privacy, sitemap |
| Accounts | Sign-up, sign-in, password reset, device list, rate limits |
| Teams | Several workspaces per user, email invitations, seat limits |
| Billing | Plans with enforced limits, invoices, manual payment approval, Stripe Checkout with signed webhooks |
| Support | Ticket threads between customers and staff |
| API | REST API, scoped keys (read-only or read and write), 120 requests a minute per key |
| Data | Export of everything as ZIP, complete deletion, CSV export in the shared modules |
| Administration | Users, workspaces, invoices, support desk, messages, blog, email log, audit log, settings |
| Live updates | Notifications over server-sent events |

## Roles

| Role | Access |
| --- | --- |
| Owner | Everything in the workspace, including plan and payments |
| Manager | Team, API keys, model and speech connection, list of extensions, activity log |
| Editor | Own conversations, extensions at any address, shared announcements and spellings |
| Viewer | Own conversations, devices, and extensions from the workspace list |
| Support (platform) | Users and workspaces (read), tickets, contact messages |
| Administrator (platform) | The whole installation |

Conversations, transcripts, tasks and memories belong to one person. No role, including owner and administrator, can open those of somebody else in the app.

## Quick start

You need Go 1.27 or newer, or Docker.

```bash
git clone https://github.com/imranbru99/omi-ai-alternative-source-code.git
cd omi-ai-alternative-source-code
go run . -demo
```

Open http://127.0.0.1:8080 and sign in with `owner@demo.test` and `demo-pass-2026`. The same password works for `admin@`, `support@`, `manager@`, `editor@` and `viewer@demo.test`. The `-demo` flag is for local testing only.

### Production

```bash
cp .env.example .env
# set BASE_URL, ADMIN_EMAIL and ADMIN_PASSWORD in .env
docker compose up -d --build
```

Put a reverse proxy with HTTPS in front of port 8080 and set `TRUST_PROXY=true` in `.env`, so that limits count each visitor and not the proxy. The proxy has to add the visitor's address to `X-Forwarded-For`, and port 8080 should be reachable only through it. Back up the `data` volume: it holds the database and the encryption key.

## Connecting a language model

A model is optional. With one, Aforesaid writes the title, the main points, and suggestions for tasks and memories. It uses any endpoint that follows the OpenAI chat completions format (OpenAI, OpenRouter, Groq, vLLM, Ollama and others). The model receives the transcript of one conversation after it ended, and every entry must name the sentence it comes from; entries without a valid sentence are dropped. Each person can switch the model off for their own conversations. Without a model, or when it fails, built-in rules find tasks and facts in English text.

Set it for the whole server with `LLM_BASE_URL`, `LLM_API_KEY` and `LLM_MODEL`, or per workspace under **Settings**. Keys are stored encrypted with AES-GCM.

To let workspaces use a model on a private address, set `ALLOW_PRIVATE_NETWORK=true`. It is off by default so that users cannot reach your internal network.

## Technology

- Go with the standard library HTTP server, router and templates
- SQLite in WAL mode with full-text search (FTS5) through a pure Go driver, so there is no CGO and no separate database
- Server-rendered pages with a small amount of plain JavaScript, no front-end build step
- One binary with every template and asset embedded
- PBKDF2 password hashing, cross-origin request protection, content security policy, private-address blocking for outgoing requests

```
main.go              start-up and shutdown
internal/platform    accounts, roles, billing, support, administration, module engine
internal/agent       model client and network safety
internal/app         conversations, sound, cards, extensions, devices
cmd/simulator        plays a text or WAV file as if it were a device
cmd/example-extension   small extension that writes tasks to a file
web                  templates, styles, scripts
```

Run the checks with `go vet ./... && go test ./...`.

## Known limits

- **There is no firmware here, and Omi hardware was not tested.** A device needs its own program that follows the documented protocol. The simulator is the only device client that was tested.
- Speakers are chosen or named by the person. The app does not recognize anybody by voice, on purpose.
- The built-in rules for tasks and memories understand English only. A model covers other languages.
- The browser's own speech recognition depends on the browser, and some browsers send the sound to their maker.
- Speech recognition was tested with a stand-in service, not with a commercial provider. Accuracy depends on the service you connect.
- Extensions are asked to delete what you delete. The app cannot check that a foreign program does it.
- Whoever runs the server can reach the database file. Text is not encrypted inside it; kept sound files, keys and secrets are.
- Backups you made earlier still contain what was deleted later.
- One server process per database. SQLite suits small and medium teams, not multi-server clusters.
- Paid plans last one month and are renewed by a new payment. There is no automatic card renewal.
- The Docker files are provided as a starting point and were not run in the release checks.
- Stripe and email need your own accounts and keys. Test them with your credentials before launch.
- The terms and privacy pages are templates and need legal review.

## License

[MIT](LICENSE)

Aforesaid is an independent project. It is not affiliated with, endorsed by or connected to Omi or Based Hardware. Product names belong to their owners and are used only to describe what this project is an alternative to. It contains no code from Omi.

## Contact

Built and maintained by **Imran Ahmed**. For custom development, installation, integrations or a tailored version of this project:

- Contact: https://imrandev.bd/contact
- Website: https://imrandev.bd
- GitHub: https://github.com/imranbru99
