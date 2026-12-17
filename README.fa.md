<div dir="rtl">

# یارکار (Yarkar)

یارکار یک ایجنت هوش مصنوعی کدنویسی متن‌باز است که برای زبان فارسی در اولویت طراحی شده و با زبان Go نوشته می‌شود.

## وضعیت

نسخه‌های M1 (هسته)، M2 (سرور و پروتکل) و M3 (رابط وب) پیاده‌سازی شده‌اند: تنظیمات، ارائه‌دهنده سازگار با OpenAI با پاسخ جریانی، حلقه عامل، ابزارهای `read_file`، `edit_file` و `list_dir` با اجازه برای ویرایش، نرمال‌سازی ورودی فارسی، کاتالوگ پیام‌های فارسی و انگلیسی، حالت تک‌دستوری خط فرمان (`yarkar "<دستور>"`)، سرور محلی HTTP/SSE روی `127.0.0.1` با توکن مخصوص هر اجرا، ذخیرهٔ نشست‌ها در `~/.yarkar/sessions`، اجرای عامل، تأییدیه‌ها و لغو، و رابط وب جاسازی‌شده در `web/` (HTML/CSS/JS ساده، بدون مرحله ساخت یا CDN). رابط وب فارسی و راست‌به‌چپ است: فهرست و تاریخچهٔ گفتگوها، چت زنده با SSE، رندر امن مارک‌داون با جداسازی دوطرفه‌نویسی برای متن انگلیسی درون خط و بلوک کد چپ‌به‌راست، کارت تأیید ابزار همراه پیش‌نمایش diff، لغو اجرا و پیام‌های خطای محلی فارسی. [docs/architecture.md](docs/architecture.md) و [docs/protocol.md](docs/protocol.md) را ببینید.

## شروع سریع

پیش‌نیازها:

- Go نسخه 1.26 یا جدیدتر
- کلید API برای یک سرویس سازگار با OpenAI (OpenAI، OpenRouter، Ollama، LM Studio و دیگران)

ساخت و اجرا:

```sh
go build -o bin/yarkar ./cmd/yarkar
export YARKAR_API_KEY="sk-..."
export YARKAR_MODEL="gpt-4o-mini"
export YARKAR_BASE_URL="https://api.openai.com/v1"   # اختیاری؛ مقدار پیش‌فرض همین است
./bin/yarkar "این تست را بررسی کن"
```

برای سرورهای محلی، `YARKAR_BASE_URL` را به نشانی سرور تنظیم کن (برای نمونه `http://127.0.0.1:11434/v1` برای Ollama) و `YARKAR_API_KEY` را به یک مقدار غیرخالی. دستور `yarkar "..."` پیش از هر ویرایش فایل با `[y/N]` اجازه می‌گیرد.

حالت سرور:

```sh
./bin/yarkar            # سرور را اجرا می‌کند، نشانی توکن را چاپ می‌کند و مرورگر را باز می‌کند
./bin/yarkar --no-open  # فقط سرور را اجرا می‌کند و نشانی توکن را چاپ می‌کند
./bin/yarkar --port 4312 --no-open
```

سرور فقط روی `127.0.0.1` گوش می‌دهد، نشانی `http://127.0.0.1:<port>/?token=<token>` را چاپ می‌کند و با Ctrl+C تمیز متوقف می‌شود. بدون `--port` از مقدار `port` در تنظیمات استفاده می‌کند (پیش‌فرض: پورت موقت). نشست‌ها در `~/.yarkar/sessions` ذخیره می‌شوند.

### تنظیمات

فایل‌های TOML اختیاری به ترتیب اولویت از کم به زیاد: `~/.yarkar/config.toml`، سپس `<project>/.yarkar/config.toml`، سپس متغیرهای محیطی (`YARKAR_BASE_URL`، `YARKAR_API_KEY`، `YARKAR_MODEL`، `YARKAR_LANG`، `YARKAR_PORT`).

```toml
schema_version = 1
base_url = "https://api.openai.com/v1"
model = "gpt-4o-mini"
lang = "fa"   # fa یا en
command_timeout_seconds = 60   # بین ۱ تا ۶۰۰؛ پیش‌فرض ۶۰
```

`command_timeout_seconds` بیشترین مدت اجرای یک فراخوانی `run_command` را تعیین می‌کند. مدل می‌تواند مدت کوتاه‌تری درخواست کند، ولی هرگز بیشتر از این مقدار.

کلید API فقط از `YARKAR_API_KEY` خوانده می‌شود؛ فایل تنظیماتی که `api_key` داشته باشد رد می‌شود.

### پروکسی

وقتی `HTTPS_PROXY`، `HTTP_PROXY` یا `NO_PROXY` تنظیم شده باشد، ارائه‌دهنده از همان متغیرهای محیطی استفاده می‌کند (رفتار استاندارد Go). در ویندوز، اگر هیچ‌یک از این متغیرها تنظیم نشده باشد، یارکار پروکسی سیستم را از Internet Settings (`ProxyEnable` و `ProxyServer`) می‌خواند و خودکار استفاده می‌کند. اگر ارائه‌دهنده در ویندوز پاسخ 401 یا 403 بدهد و پروکسی تنظیم نشده باشد، پیام خطا یادآوری می‌کند که `HTTPS_PROXY` یا `HTTP_PROXY` را تنظیم کنی. نشانی‌های loopback (برای نمونه Ollama روی `127.0.0.1`) همیشه از پروکسی رد می‌شوند. لینوکس و مک فقط از متغیرهای محیطی استفاده می‌کنند.

گزینه‌ها: `--config <path>`، `--project <dir>`، `--lang fa|en`، `--no-open`، `--port <n>`، `--version`، `-h`/`--help`.

## توسعه

یارکار اول از کتابخانه استاندارد Go استفاده می‌کند و به CGO نیاز ندارد.

بررسی‌هایی که CI در هر درخواست ادغام و هر push به شاخه `main` اجرا می‌کند:

```sh
gofmt -l .
go vet ./...
staticcheck ./...
go test -race -count=1 ./...
go build ./...
```

یک بررسی کامپایل متقابل هم برای سیستم‌عامل‌های linux، darwin و windows روی معماری‌های amd64 و arm64 اجرا می‌شود.

بررسی کارایی:

```sh
go build -o bin/yarkar ./cmd/yarkar
scripts/bench.sh ./bin/yarkar
```

## مشارکت

پیش از باز کردن issue یا درخواست ادغام، [CONTRIBUTING.md](CONTRIBUTING.md) و [AGENTS.md](AGENTS.md) را بخوانید. همه کارها از طریق issue و درخواست ادغام (Pull Request) انجام می‌شود.

## مجوز

MIT. فایل [LICENSE](LICENSE) را ببینید.

</div>
