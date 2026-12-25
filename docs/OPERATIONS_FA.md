# راهنمای نصب و مدیریت IranStock Watcher Go

> توجه: نسخه فعلی فقط اسکلت HTTP و Health Check است. پنل، پایش بازار و ربات هنوز به Go منتقل نشده‌اند.

## نصب تک‌خطی Ubuntu/Debian

```bash
curl -fsSL https://raw.githubusercontent.com/hatinati2/IranStock-Watcher-go/main/install.sh | sudo bash
```

نصب‌کننده در صورت نیاز Go رسمی را دریافت می‌کند، سورس را در `/opt/iranstock-watcher-go/app` می‌گیرد، باینری می‌سازد و سرویس مستقل `iranstock-watcher-go.service` را نصب و اجرا می‌کند.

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

لاگ از زمان بوت فعلی:

```bash
sudo journalctl -u iranstock-watcher-go -b --no-pager
```

## شروع، توقف و راه‌اندازی مجدد

```bash
sudo systemctl start iranstock-watcher-go
sudo systemctl stop iranstock-watcher-go
sudo systemctl restart iranstock-watcher-go
```

## به‌روزرسانی

```bash
sudo bash /opt/iranstock-watcher-go/app/update.sh
```

اسکریپت فقط وقتی سرویس قبل از آپدیت فعال بوده، آن را restart می‌کند. ابتدا کد را دریافت و Build می‌کند؛ اگر Build یا Health Check شکست بخورد، نسخه قبلی باینری و commit را برمی‌گرداند. تنظیمات محیطی را جایگزین نمی‌کند.

## تست HTTP روی خود سرور

```bash
curl -i http://127.0.0.1:8080/
curl -i http://127.0.0.1:8080/healthz
curl -i http://127.0.0.1:8080/readyz
curl -i http://127.0.0.1:8080/api/v1/info
```

بررسی پورت:

```bash
sudo ss -ltnp | grep ':8080'
```

## تنظیم آدرس و پورت

فایل تنظیمات:

```bash
sudo nano /etc/default/iranstock-watcher-go
```

مقدار پیش‌فرض:

```ini
HTTP_ADDR=0.0.0.0:8080
```

پس از تغییر آدرس یا پورت، سرویس را restart کن. مقدار `0.0.0.0` یعنی برنامه روی همه رابط‌های IPv4 گوش می‌دهد؛ دسترسی از بیرون همچنان به شبکه و فایروال موجود سرور بستگی دارد. نصب‌کننده هیچ قانون فایروالی را تغییر نمی‌دهد. این نسخه هنوز پنل مدیریتی یا احراز هویت ندارد و فعلاً فقط مسیرهای سلامت را ارائه می‌کند.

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

وب‌سرور این پروژه فقط HTTP است و از `ListenAndServe` استفاده می‌کند؛ HTTPS listener، WebSocket، HTTP Upgrade، Xray، sing-box، VLESS و تونل‌های دیگر در این پروژه مجاز نیستند. برخی سرویس‌های بیرونی ممکن است فقط HTTPS ارائه کنند؛ HTTPS همچنان HTTP روی TLS است. این موضوع با «فقط HTTP بدون WebSocket/تونل» متفاوت است.
