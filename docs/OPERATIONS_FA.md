# راهنمای نصب و مدیریت IranStock Watcher Go

> نسخه فعلی یک landing page موقت، مسیرهای سلامت و زیرساخت HTTP دارد. فرم ورود و پنل کامل هنوز در حال انتقال از نسخه قبلی هستند.

## نصب تک‌خطی Ubuntu/Debian

```bash
curl -fsSL https://raw.githubusercontent.com/hatinati2/IranStock-Watcher-go/main/install.sh | sudo bash
```

در نصب تازه، نصب‌کننده پورت و مسیر پنل را می‌پرسد. نمونه خروجی موردنظر:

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
```

در این نمونه آدرس ورود به صفحه اصلی:

```text
http://IP-SERVER:8080/iranstock/
```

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
