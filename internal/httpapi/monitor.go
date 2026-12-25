package httpapi

import (
	"net/http"
	"time"

	"github.com/hatinati2/IranStock-Watcher-go/internal/collector"
)

const monitorEnabledStateKey = "monitor_enabled"

type dashboardStatusResponse struct {
	Running       bool   `json:"running"`
	Pending       int    `json:"pending"`
	Messages      int    `json:"messages"`
	TSETMCLastOK  string `json:"tsetmc_last_ok"`
	CodalLastOK   string `json:"codal_last_ok"`
	TSETMCError   string `json:"tsetmc_error"`
	CodalError    string `json:"codal_error"`
	TelegramError string `json:"telegram_error"`
}

func (s *Server) monitorStartPOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	if s.store == nil || s.monitor == nil {
		http.Error(w, "سرویس پایش در دسترس نیست.", http.StatusServiceUnavailable)
		return
	}
	watchlist, err := s.store.Watchlist(r.Context())
	if err != nil {
		http.Error(w, "خواندن واچ‌لیست ناموفق بود.", http.StatusInternalServerError)
		return
	}
	if len(watchlist) == 0 {
		http.Redirect(w, r, s.basePath+"/?monitor=empty", http.StatusSeeOther)
		return
	}
	if err := s.store.SetState(r.Context(), monitorEnabledStateKey, true); err != nil {
		http.Error(w, "ذخیره وضعیت پایش ناموفق بود.", http.StatusInternalServerError)
		return
	}
	if !s.monitor.Start() && !s.monitor.Running() {
		_ = s.store.SetState(r.Context(), monitorEnabledStateKey, false)
		http.Error(w, "شروع worker پایش ممکن نشد.", http.StatusServiceUnavailable)
		return
	}
	http.Redirect(w, r, s.basePath+"/?monitor=started", http.StatusSeeOther)
}

func (s *Server) monitorStopPOST(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	if s.store == nil {
		http.Error(w, "پایگاه داده تنظیم نشده است.", http.StatusServiceUnavailable)
		return
	}
	if err := s.store.SetState(r.Context(), monitorEnabledStateKey, false); err != nil {
		http.Error(w, "ذخیره وضعیت توقف پایش ناموفق بود.", http.StatusInternalServerError)
		return
	}
	if s.monitor != nil {
		s.monitor.Stop()
	}
	http.Redirect(w, r, s.basePath+"/?monitor=stopped", http.StatusSeeOther)
}

func (s *Server) apiStatusGET(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	pending, err := s.store.PendingDeliveryCount(r.Context())
	if err != nil {
		http.Error(w, "خواندن وضعیت صف ارسال ناموفق بود.", http.StatusInternalServerError)
		return
	}
	messages, err := s.store.Messages(r.Context(), 1000)
	if err != nil {
		http.Error(w, "خواندن تعداد پیام‌ها ناموفق بود.", http.StatusInternalServerError)
		return
	}
	status, err := collectorStatus(s.store, r)
	if err != nil {
		http.Error(w, "خواندن وضعیت جمع‌آوری ناموفق بود.", http.StatusInternalServerError)
		return
	}
	payload := dashboardStatusResponse{
		Pending: pending, Messages: len(messages),
		TSETMCLastOK: formatStatusTime(status.TSETMC.LastSuccessAt),
		CodalLastOK:  formatStatusTime(status.Codal.LastSuccessAt),
		TSETMCError:  status.TSETMC.LastError,
		CodalError:   status.Codal.LastError,
	}
	if s.monitor != nil {
		payload.Running = s.monitor.Running()
	}
	if found, err := s.store.GetState(r.Context(), "telegram_last_error", &payload.TelegramError); err != nil {
		http.Error(w, "خواندن وضعیت تلگرام ناموفق بود.", http.StatusInternalServerError)
		return
	} else if !found {
		payload.TelegramError = ""
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) apiMessagesGET(w http.ResponseWriter, r *http.Request) {
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}
	messages, err := s.store.Messages(r.Context(), 250)
	if err != nil {
		http.Error(w, "خواندن پیام‌ها ناموفق بود.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, messages)
}

func (s *Server) dashboardScriptGET(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	_, _ = w.Write([]byte(dashboardScript))
}

func formatStatusTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.Format(time.RFC3339)
}

const dashboardScript = `(() => {
  const base = document.body.dataset.basePath || '';
  const text = (id, value) => {
    const node = document.getElementById(id);
    if (node) node.textContent = value == null || value === '' ? '-' : String(value);
  };
  async function refreshStatus() {
    try {
      const response = await fetch(base + '/api/status', {cache: 'no-store', credentials: 'same-origin'});
      if (!response.ok) throw new Error('status request failed');
      const status = await response.json();
      const running = Boolean(status.running);
      text('run-state', running ? 'فعال' : 'متوقف');
      text('monitor-status-detail', running
        ? 'سامانه در حال بررسی دوره‌ای داده‌ها است.'
        : 'در حال حاضر بررسی دوره‌ای نمادها انجام نمی‌شود.');
      const start = document.getElementById('start-monitor-button');
      const stop = document.getElementById('stop-monitor-button');
      if (start) start.disabled = running;
      if (stop) stop.disabled = !running;
      text('pending-count', status.pending);
      text('message-count', status.messages);
      text('tsetmc-last', status.tsetmc_last_ok || 'هنوز دریافت موفقی ثبت نشده است.');
      text('codal-last', status.codal_last_ok || 'هنوز دریافت موفقی ثبت نشده است.');
      text('tsetmc-error', status.tsetmc_error);
      text('codal-error', status.codal_error);
      text('telegram-error', status.telegram_error);
    } catch (_) {
      text('monitor-status-detail', 'ارتباط با سرور برای دریافت وضعیت پایش برقرار نشد.');
      text('run-state', 'نامشخص');
    }
  }
  async function refreshMessages() {
    try {
      const response = await fetch(base + '/api/messages', {cache: 'no-store', credentials: 'same-origin'});
      if (!response.ok) throw new Error('messages request failed');
      const rows = await response.json();
      const body = document.getElementById('messages-body');
      if (!body) return;
      body.replaceChildren();
      if (!Array.isArray(rows) || rows.length === 0) {
        const tr = document.createElement('tr');
        const td = document.createElement('td');
        td.colSpan = 5;
        td.className = 'muted';
        td.textContent = 'هنوز گزارشی دریافت نشده است.';
        tr.appendChild(td);
        body.appendChild(tr);
        return;
      }
      rows.forEach(item => {
        const tr = document.createElement('tr');
        [item.published_at, item.source === 'codal' ? 'کدال' : 'پیام ناظر',
         item.symbol, item.title, item.delivery_status].forEach((value, index) => {
          const td = document.createElement('td');
          td.textContent = value || '-';
          if (index === 0) td.className = 'nowrap';
          if (index === 3 && typeof item.url === 'string' && /^https?:\/\//i.test(item.url)) {
            const link = document.createElement('a');
            link.href = item.url;
            link.target = '_blank';
            link.rel = 'noopener noreferrer';
            link.textContent = value || '-';
            td.textContent = '';
            td.appendChild(link);
          }
          tr.appendChild(td);
        });
        body.appendChild(tr);
      });
    } catch (_) {}
  }
  refreshStatus();
  refreshMessages();
  window.setInterval(refreshStatus, 5000);
  window.setInterval(refreshMessages, 10000);
})()`
