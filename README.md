# راهنمای سریع نصب و مدیریت سرور

**نصب تک‌خطی روی Ubuntu/Debian:**

```bash
curl -fsSL https://raw.githubusercontent.com/hatinati2/IranStock-Watcher-go/main/install.sh | sudo bash
```

در نصب تازه، پورت و مسیر پنل پرسیده می‌شود. نمونه آدرس:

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

> وب‌سرور فقط HTTP است و روی `0.0.0.0:PORT` گوش می‌دهد. مسیر URL با `PANEL_PATH` تنظیم می‌شود. داده‌های نسخه Go در `/var/lib/iranstock-watcher-go/data/iranstock.db` ذخیره می‌شوند و به دیتابیس نسخه Python دست نمی‌زنند. صفحه فعلی موقت است و پنل مدیریتی کامل هنوز منتقل نشده است.

---

# IranStock Watcher — Go

بازنویسی مستقل پروژه دیده‌بان بورس ایران با زبان Go.

## اصل غیرقابل‌مذاکره شبکه

- وب‌سرور فقط HTTP است؛ TLS listener و راه‌اندازی HTTPS برای پنل وجود ندارد.
- پشتیبانی از WebSocket، ارتقای اتصال (Upgrade) و پروتکل‌های تونلی وجود نخواهد داشت.
- هیچ Xray، sing-box، VLESS، Hysteria یا لایه انتقال غیر HTTP به این مخزن اضافه نمی‌شود.
- برخی سرویس‌های بیرونی ممکن است فقط HTTPS ارائه کنند؛ هرگونه ارتباط خروجی از این نوع باید جداگانه بررسی شود و هرگز باعث فعال‌شدن HTTPS listener برای پنل نخواهد شد.

## وضعیت فعلی

این مخزن شامل زیرساخت HTTP، مسیر پایه قابل تنظیم، صفحه موقت، مسیرهای سلامت و CI است. قابلیت‌های اصلی بازار و پنل مدیریتی نسخه Python هنوز منتقل نشده‌اند.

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

## اجرای توسعه

```bash
HTTP_ADDR=0.0.0.0:8080 PANEL_PATH=/iranstock go run ./cmd/server
```

تست و ساخت:

```bash
gofmt -w .
go vet ./...
go test -race ./...
go build ./cmd/server
```
