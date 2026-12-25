# راهنمای نصب و مدیریت IranStock Watcher Go

> صفحه ورود مدیر، نشست امضاشده، CSRF، محدودیت تلاش‌های ورود و داشبورد پایه Go فعال‌اند. امکانات بازار و سایر بخش‌های مدیریتی هنوز کامل منتقل نشده‌اند.

## نصب تک‌خطی Ubuntu/Debian

```bash
curl -fsSL https://raw.githubusercontent.com/hatinati2/IranStock-Watcher-go/main/install.sh | sudo bash
```

در نصب تازه، نصب‌کننده پورت، مسیر پنل، نام مدیر و رمز مدیر Go را می‌پرسد. رمز باید حداقل ۱۲ نویسه داشته باشد. فقط hash رمز در تنظیمات ذخیره می‌شود؛ متن رمز در فایل نوشته نمی‌شود. نمونه URL ورود:

```text
http://IP-SERVER:8080/iranstock/
```

مقدار bind سرویس `0.0.0.0:PORT` است. مقدار مسیر در متغیر `PANEL_PATH` ذخیره می‌شود. در اجرای غیرتعاملی یا هنگام ایجاد مسیر به‌صورت خودکار، پیش‌فرض‌ها پورت 8080 و مسیر `/iranstock` هستند.

## تنظیم آدرس، پورت و مسیر

```bash
sudo nano /etc/default/iranstock-watcher-go
```

نمونه:

```ini
HTTP_ADDR=0.0.0.0:8080
PANEL_PATH=/iranstock
ADMIN_USER=admin
ADMIN_PASSWORD_HASH='pbkdf2:sha256:...'
SESSION_SECRET=مقدار-تصادفی-حداقل-۳۲-بایتی
```

در این نمونه آدرس ورود مدیر:

```text
http://IP-SERVER:8080/iranstock/
```

فایل تنظیمات حاوی hash رمز و کلید نشست است و باید فقط برای root خواندنی باشد (نصب‌کننده مجوز 0600 را تنظیم می‌کند). برای تغییر رمز، hash تازه را با `/opt/iranstock-watcher-go/bin/iranstock-password-hash` از ورودی استاندارد بسازید و مقدار `ADMIN_PASSWORD_HASH` را جایگزین کنید؛ رمز خام را در فایل تنظیمات ننویسید.

پس از تغییر این مقادیر:

```bash
sudo systemctl restart iranstock-watcher-go
```

نصب‌کننده هیچ قانون فایروالی را تغییر نمی‌دهد. دسترسی از بیرون تابع شبکه و فایروال موجود سرور است.

## وضعیت سرویس

```bash
sudo systemctl status iranstock-watcher-go --no-pager --full
sudo systemctl is-active iranstock-watcher-go
sudo systemctl is-enabled iranstock-watcher-go
```

## مشاهده لاگ

۱۰۰ خط آخر:

```bash
sudo journalctl -u iranstock-watcher-go -n 100 --no-pager
```

مشاهده زنده:

```bash
sudo journalctl -u iranstock-watcher-go -f
```

فقط خطاها:

```bash
sudo journalctl -u iranstock-watcher-go -p err -n 100 --no-pager
```

## شروع، توقف و راه‌اندازی مجدد

```bash
sudo systemctl start iranstock-watcher-go
sudo systemctl stop iranstock-watcher-go
sudo systemctl restart iranstock-watcher-go
```

## تست HTTP

با مسیر پیش‌فرض:

```bash
curl -i http://127.0.0.1:8080/iranstock/
curl -i http://127.0.0.1:8080/iranstock/healthz
curl -i http://127.0.0.1:8080/iranstock/readyz
curl -i http://127.0.0.1:8080/iranstock/api/v1/info
```

بررسی پورت:

```bash
sudo ss -ltnp | grep ':8080'
```

## به‌روزرسانی

```bash
sudo bash /opt/iranstock-watcher-go/app/update.sh
```

اسکریپت فقط وقتی سرویس قبل از آپدیت فعال بوده، آن را restart می‌کند. ابتدا کد را دریافت و Build می‌کند؛ اگر Build یا Health Check شکست بخورد، نسخه قبلی باینری و commit را برمی‌گرداند. تنظیمات سفارشی `HTTP_ADDR` و `PANEL_PATH` حفظ می‌شوند.

## حذف سرویس

حذف سرویس و باینری، با نگه‌داشتن سورس و تنظیمات:

```bash
sudo bash /opt/iranstock-watcher-go/app/uninstall.sh
```

حذف کامل سورس، toolchain، تنظیمات و داده‌های مسیر این پروژه (نیازمند تایید متنی DELETE):

```bash
sudo bash /opt/iranstock-watcher-go/app/uninstall.sh --purge
```

## مسیرها

| مورد | مسیر |
|---|---|
| سورس Git | `/opt/iranstock-watcher-go/app` |
| باینری | `/opt/iranstock-watcher-go/bin/iranstock-watcher-go` |
| تنظیمات محیطی | `/etc/default/iranstock-watcher-go` |
| داده‌های runtime | `/var/lib/iranstock-watcher-go` |
| سرویس systemd | `/etc/systemd/system/iranstock-watcher-go.service` |

## سیاست انتقال

وب‌سرور فقط HTTP است و از `ListenAndServe` استفاده می‌کند؛ HTTPS listener، WebSocket، HTTP Upgrade، Xray، sing-box، VLESS و تونل‌های دیگر در این پروژه مجاز نیستند. هیچ قانون فایروالی توسط نصب‌کننده تغییر نمی‌کند.


## صفحات فعلی پنل Go

پس از ورود مدیر، این مسیرها در دسترس هستند:

- `/settings`: تنظیمات پایش و مقصدهای تلگرام.
- `/watchlist`: افزودن، مشاهده و حذف نماد با InsCode.
- `/messages`: تاریخچه ۱۰۰ پیام آخر ذخیره‌شده در دیتابیس Go.

فیلدهای محرمانه مانند token، API Hash و پراکسی هنگام نمایش دوباره خالی می‌مانند تا مقدار قبلی افشا نشود. برای حفظ مقدار فعلی، فیلد را خالی بگذارید؛ برای حذف آن، گزینه پاک‌کردن مربوط را فعال کنید.

جست‌وجوی زنده نماد و جمع‌آوری داده هنوز متصل نشده‌اند؛ افزودن واچ‌لیست در این مرحله با کد نماد انجام می‌شود.


## جست‌وجوی داده‌های بیرونی

- `/symbols`: جست‌وجوی نماد در API عمومی TSETMC و امکان افزودن نتیجه به واچ‌لیست.
- `/codal`: جست‌وجوی اطلاعیه‌های Codal بر اساس نماد و مرور صفحات نتیجه.
- این جست‌وجوها هنگام درخواست مدیر از سرور اجرا می‌شوند؛ در این نسخه collector یا polling زمان‌بندی‌شده‌ای فعال نمی‌شود.
- APIهای عمومی منابع رسمی با SLA نیستند و ممکن است پاسخ 403/429، محدودیت IP یا تغییر ساختار داشته باشند. در صورت 429، مدتی صبر کنید و دوباره جست‌وجو کنید.
- درخواست‌ها از HTTPS خروجی به APIهای این سرویس‌ها استفاده می‌کنند؛ پنل ورودی همچنان HTTP-only است و هیچ HTTPS listener به برنامه اضافه نشده است.
