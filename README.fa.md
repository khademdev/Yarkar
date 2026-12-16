<div dir="rtl">

# یارکار (Yarkar)

یارکار یک ایجنت هوش مصنوعی کدنویسی متن‌باز است که برای زبان فارسی در اولویت طراحی شده و با زبان Go نوشته می‌شود.

## وضعیت

نسخه M1 (هسته) پیاده‌سازی شده است: تنظیمات، ارائه‌دهنده سازگار با OpenAI با پاسخ جریانی، حلقه عامل، ابزارهای `read_file`، `edit_file` و `list_dir` با اجازه برای ویرایش، نرمال‌سازی ورودی فارسی، کاتالوگ پیام‌های فارسی و انگلیسی، و حالت تک‌دستوری خط فرمان (`yarkar "<دستور>"`). سرور محلی، نقاط پایانی پروتکل و رابط وب در M2 و M3 اضافه می‌شوند. [docs/architecture.md](docs/architecture.md) و [docs/protocol.md](docs/protocol.md) را ببینید.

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

### تنظیمات

فایل‌های TOML اختیاری به ترتیب اولویت از کم به زیاد: `~/.yarkar/config.toml`، سپس `<project>/.yarkar/config.toml`، سپس متغیرهای محیطی (`YARKAR_BASE_URL`، `YARKAR_API_KEY`، `YARKAR_MODEL`، `YARKAR_LANG`، `YARKAR_PORT`).

```toml
schema_version = 1
base_url = "https://api.openai.com/v1"
model = "gpt-4o-mini"
lang = "fa"   # fa یا en
```

کلید API فقط از `YARKAR_API_KEY` خوانده می‌شود؛ فایل تنظیماتی که `api_key` داشته باشد رد می‌شود.

گزینه‌ها: `--config <path>`، `--project <dir>`، `--lang fa|en`، `--version`، `-h`/`--help`.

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
