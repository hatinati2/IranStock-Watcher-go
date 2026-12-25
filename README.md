# راهنمای سریع نصب و مدیریت سرور

**نصب تک‌خطی روی Ubuntu/Debian:**

```bash
curl -fsSL https://raw.githubusercontent.com/hatinati2/IranStock-Watcher-go/main/install.sh | sudo bash
```

**وضعیت و لاگ‌ها:**

```bash
sudo systemctl status iranstock-watcher-go --no-pager --full
sudo journalctl -u iranstock-watcher-go -n 100 --no-pager
sudo journalctl -u iranstock-watcher-go -f
sudo journalctl -u iranstock-watcher-go -p err -n 100 --no-pager
```

**شروع، توقف و راه‌اندازی مجدد:**

```bash
sudo systemctl start iranstock-watcher-go
sudo systemctl stop iranstock-watcher-go
sudo systemctl restart iranstock-watcher-go
```

**آپدیت امن:**

```bash
sudo bash /opt/iranstock-watcher-go/app/update.sh
```

**تست محلی HTTP:**

```bash
curl -i http://127.0.0.1:8080/healthz
```

**حذف سرویس (بدون حذف سورس و تنظیمات):**

```bash
sudo bash /opt/iranstock-watcher-go/app/uninstall.sh
```

راهنمای کامل: [docs/OPERATIONS_FA.md](docs/OPERATIONS_FA.md)

> این نسخه فقط اسکلت اولیه HTTP و مسیرهای سلامت است؛ قابلیت‌های اصلی بازار و پنل هنوز منتقل نشده‌اند. وب‌سرور به‌صورت پیش‌فرض روی 0.0.0.0:8080 گوش می‌دهد (همه رابط‌های IPv4). نصب‌کننده هیچ قانون فایروالی را تغییر نمی‌دهد.

---

# IranStock Watcher — Go

بازنویسی مستقل پروژه دیده‌بان بورس ایران با زبان Go.

## اصل غیرقابل‌مذاکره شبکه

- وب‌سرور این برنامه **فقط HTTP** گوش می‌دهد؛ TLS listener و راه‌اندازی HTTPS برای پنل وجود ندارد.
- پشتیبانی از WebSocket، ارتقای اتصال (Upgrade) و پروتکل‌های تونلی در پروژه وجود نخواهد داشت.
- وابستگی‌ها و ارتباطات شبکه‌ای باید بر پایه HTTP باشند؛ هیچ Xray، sing-box، VLESS، Hysteria یا لایه انتقال غیر HTTP به این مخزن اضافه نمی‌شود.
- نکته فنی: بعضی سرویس‌های بیرونی، از جمله Telegram Bot API، اتصال HTTPS را الزامی می‌کنند. HTTPS همان خانواده HTTP روی TLS است، اما اگر شرط شما «HTTP ساده و بدون TLS حتی برای ارتباط خروجی» باشد، اتصال به چنین سرویس‌هایی ممکن نخواهد بود. تا روشن بودن این مرز، در این اسکلت هیچ اتصال خروجی به تلگرام ساخته نشده است.

## وضعیت فعلی

این مخزن تازه ایجاد شده و فعلاً **مرحله صفر: زیرساخت HTTP و سلامت سرویس** در آن قرار دارد:

- سرور HTTP با تنظیم آدرس از متغیر محیطی HTTP_ADDR
- مسیرهای /healthz، /readyz و /api/v1/info
- رد صریح درخواست WebSocket Upgrade
- خاموش‌شدن تمیز با SIGINT/SIGTERM
- تست‌های واحد و GitHub Actions برای قالب‌بندی، vet، test و build
- فقط کتابخانه استاندارد Go؛ بدون وابستگی ثالث

قابلیت‌های نسخه Python هنوز به این مخزن منتقل نشده‌اند. مراحل بعدی باید به‌صورت گام‌به‌گام و با تست مستقل انجام شوند: تنظیمات و ذخیره‌سازی، کلاینت‌های HTTP منابع بازار، پایش TSETMC، کدال، صف اعلان، و در نهایت پنل مدیریتی.

## اجرا در محیط توسعه

نیازمند Go 1.22 یا جدیدتر:

```bash
go run ./cmd/server
```

به‌صورت پیش‌فرض سرور روی 0.0.0.0:8080 گوش می‌دهد و از طریق IP سرور و پورت 8080 با HTTP قابل دسترسی است. برای تغییر آدرس:

```bash
HTTP_ADDR=0.0.0.0:8080 go run ./cmd/server
```

تست و ساخت:

```bash
gofmt -w .
go vet ./...
go test -race ./...
go build ./cmd/server
```

## مسیرهای فعلی

| مسیر | کاربرد |
|---|---|
| GET / | معرفی سرویس |
| GET /healthz | سلامت پردازش |
| GET /readyz | آمادگی پاسخ‌گویی |
| GET /api/v1/info | اطلاعات نسخه و سیاست انتقال |

## اصول توسعه

1. ابتدا تست، سپس پیاده‌سازی.
2. همه درخواست‌های شبکه‌ای باید timeout، محدودیت اندازه پاسخ و مدیریت خطا داشته باشند.
3. هیچ Secret یا توکنی وارد Git یا لاگ نمی‌شود.
4. مهاجرت قابلیت‌ها باید مرحله‌ای باشد؛ تا زمان تکمیل و تست هر مرحله، نسخه Python عملیاتی دست‌نخورده می‌ماند.
5. هیچ قابلیت WebSocket یا انتقال غیر HTTP پذیرفته نیست.
