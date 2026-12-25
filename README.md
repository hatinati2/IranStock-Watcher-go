# راهنمای سریع نصب و مدیریت سرور

**نصب تک‌خطی روی Ubuntu/Debian:**

```bash
curl -fsSL https://raw.githubusercontent.com/hatinati2/IranStock-Watcher-go/main/install.sh | sudo bash
```

در نصب تازه، پورت، مسیر پنل و اطلاعات مدیر Go پرسیده می‌شود. رمز عبور حداقل ۱۲ نویسه است و فقط hash آن در فایل تنظیمات محافظت‌شده ذخیره می‌شود. پس از نصب، صفحه ورود در نمونه آدرس زیر در دسترس است:

```text
http://IP-SERVER:8080/iranstock/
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

**حذف سرویس:**

```bash
sudo bash /opt/iranstock-watcher-go/app/uninstall.sh
```

راهنمای کامل: [docs/OPERATIONS_FA.md](docs/OPERATIONS_FA.md)

> وب‌سرور فقط HTTP است و روی `0.0.0.0:PORT` گوش می‌دهد. مسیر URL با `PANEL_PATH` تنظیم می‌شود. داده‌های Go در `/var/lib/iranstock-watcher-go/data/iranstock.db` ذخیره می‌شوند. ورود مدیر، نشست امضاشده، CSRF و محدودیت تلاش ورود پیاده‌سازی شده‌اند. workerها پیام‌های ناظر TSETMC و اطلاعیه‌های نمادهای واچ‌لیست را دریافت می‌کنند و صف پایدار تلگرام را با Bot API رسمی مصرف می‌کنند. فیلتر کلمات کلیدی و صف مستقل هشدارهای مدیریتی نیز فعال‌اند. پنل فقط HTTP است؛ تماس خروجی با Bot API از HTTPS انجام می‌شود. نسخه Python مستقل و دست‌نخورده می‌ماند.

---

# IranStock Watcher — Go

بازنویسی مستقل پروژه دیده‌بان بورس ایران با زبان Go.

## اصل غیرقابل‌مذاکره شبکه

- وب‌سرور فقط HTTP است؛ TLS listener و راه‌اندازی HTTPS برای پنل وجود ندارد.
- پشتیبانی از WebSocket، ارتقای اتصال (Upgrade) و پروتکل‌های تونلی وجود نخواهد داشت.
- هیچ Xray، sing-box، VLESS، Hysteria یا لایه انتقال غیر HTTP به این مخزن اضافه نمی‌شود.
- برخی سرویس‌های بیرونی، از جمله TSETMC، کدال و Telegram Bot API، با HTTPS خروجی فراخوانی می‌شوند؛ این موضوع هرگز باعث فعال‌شدن HTTPS listener برای پنل نخواهد شد.

## وضعیت فعلی

این مخزن شامل زیرساخت HTTP، SQLite مستقل، ورود مدیر، تنظیمات پایش و تلگرام، مدیریت واچ‌لیست، جست‌وجوی نماد TSETMC، جست‌وجوی اطلاعیه‌های کدال، workerهای دریافت داده، فیلتر کلمات کلیدی، worker ارسال تلگرام و سامانهٔ هشدار مدیریتی با ربات جداگانه است.

## مسیر URL

متغیر `HTTP_ADDR` آدرس bind و پورت و متغیر `PANEL_PATH` مسیر پنل را تعیین می‌کند. برای مثال:

```ini
HTTP_ADDR=0.0.0.0:8080
PANEL_PATH=/iranstock
```

URL مرورگر:

```text
http://IP-SERVER:8080/iranstock/
```

مسیرهای health نیز زیر همین prefix هستند: `/iranstock/healthz` و `/iranstock/readyz`.

## تنظیم ورود مدیر در محیط توسعه

برای اجرا باید سه متغیر `ADMIN_USER`، `ADMIN_PASSWORD_HASH` و `SESSION_SECRET` تنظیم شوند. هش رمز را با ابزار پروژه می‌توان ساخت:

```bash
read -rsp "رمز مدیر: " ADMIN_PASSWORD; echo
HASH="$(printf '%s' "$ADMIN_PASSWORD" | go run ./cmd/password-hash)"
unset ADMIN_PASSWORD
export ADMIN_USER=admin
export ADMIN_PASSWORD_HASH="$HASH"
export SESSION_SECRET="$(od -An -N32 -tx1 /dev/urandom | tr -d '[:space:]')"
```

سپس سرور را اجرا کنید:

```bash
HTTP_ADDR=0.0.0.0:8080 PANEL_PATH=/iranstock go run ./cmd/server
```

تست و ساخت:

```bash
gofmt -w .
go vet ./...
go test -race ./...
go build ./...
```


## ارسال پیام‌های تلگرام

پس از ورود مدیر، در صفحه `/settings` توکن ربات و مقصدهای ارسال را تنظیم کنید:

- `telegram_token`: توکن Bot API که از BotFather دریافت می‌کنید.
- `telegram_tsetmc_channel_id`: مقصد پیام‌های ناظر TSETMC.
- `telegram_codal_channel_id`: مقصد اطلاعیه‌های کدال.
- اگر مقصد اختصاصی منبع خالی باشد، `telegram_channel_id` و سپس `telegram_chat_id` به‌عنوان fallback استفاده می‌شوند.

ارسال‌کننده از `sendMessage` در Telegram Bot API استفاده می‌کند. ارسال‌ها plain text و حداکثر ۴۰۹۶ نویسه‌اند. سرعت ارسال به‌صورت محافظه‌کارانه حدود یک پیام در ۳٫۱ ثانیه محدود شده است. خطاهای موقت با backoff و حداکثر ۱۲ تلاش مجدد انجام می‌شوند؛ خطاهای دائمی مانند 400/401/403 در وضعیت failed ثبت می‌شوند. پاسخ 429 مقدار Retry-After را رعایت می‌کند.

در صفحه تنظیمات، دکمه «بررسی اتصال و اعتبار توکن» متد `getMe` را اجرا می‌کند و نام ربات را نشان می‌دهد؛ این آزمون هیچ پیام آزمایشی به کانال نمی‌فرستد و مجوز ارسال در مقصد را نمی‌سنجد. در صفحه `/messages` خطای هر مقصد و تعداد تلاش‌ها دیده می‌شود و می‌توان هر تحویل `failed` را به‌صورت دستی به صف برگرداند. پس از زدن تلاش مجدد، worker معمولی آن را ارسال می‌کند.

### فیلتر پیام‌ها و هشدارهای مدیریتی

فیلترهای `include_keywords` و `exclude_keywords` در تنظیمات پایش، روی عنوان و متن پیام‌های ناظر TSETMC اعمال می‌شوند. عبارت‌ها را با ویرگول انگلیسی یا فارسی جدا کنید؛ وجود حداقل یکی از عبارت‌های مجاز کافی است و تطبیق هر عبارت مستثنا، پیام را حذف می‌کند. تطبیق بدون حساسیت به بزرگی حروف لاتین و با یکسان‌سازی حروف متداول عربی/فارسی انجام می‌شود. مطابق منطق نسخهٔ Python، این دو فیلتر روی اطلاعیه‌های کدال اعمال نمی‌شوند.

صفحه `/alerts` برای تنظیم **یک ربات هشدار جدا از ربات پیام‌های بازار** است. هشدارهای خطاهای دریافت TSETMC و کدال در SQLite ثبت می‌شوند؛ رخداد تکراری حداکثر هر ۱۵ دقیقه یادآوری می‌شود و پس از موفقیت دریافت، پیام بازیابی صف می‌شود. worker هشدار از backoff و صف ماندگار استفاده می‌کند. دکمه «ارسال پیام آزمایشی» در همین صفحه واقعاً یک پیام تلگرامی به مقصد ذخیره‌شده می‌فرستد؛ آن را فقط زمانی بزنید که ارسال واقعی مدنظر است.

برای ارسال به کانال، ربات باید عضو و دارای مجوز ارسال باشد. برای چت خصوصی، کاربر ابتدا باید ربات را Start کند. توکن خالی یا مقصد خالی باعث می‌شود صف ارسال مصرف نشود.

`telegram_api_id` و `telegram_api_hash` برای Bot API لازم نیستند و این sender از آن‌ها استفاده نمی‌کند. مقادیر `telegram_proxy` و `telegram_proxy_pool` نیز در sender فعلی استفاده نمی‌شوند؛ هیچ پراکسی SOCKS یا تونل غیر HTTP ایجاد نمی‌شود.

توکن در فایل دیتابیس Go ذخیره می‌شود که مجوز فایل آن 0600 است و در صفحه تنظیمات دوباره نمایش داده نمی‌شود؛ اما در دیتابیس رمزنگاری‌شده نیست. از آن مهم‌تر، چون پنل HTTP است، توکن هنگام ارسال فرم تنظیمات روی شبکه رمزنگاری انتقال ندارد. فقط روی شبکه قابل اعتماد و با محدودکردن پورت پنل استفاده کنید.

صف از نوع at-least-once است: اگر Telegram پیام را بپذیرد ولی سرویس پیش از ثبت وضعیت sent متوقف شود، ممکن است پس از انقضای lease پیام دوباره ارسال شود.
