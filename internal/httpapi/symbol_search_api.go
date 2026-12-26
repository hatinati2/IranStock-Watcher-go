package httpapi

import (
	"net/http"
	"strings"

	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
)

func (s *Server) symbolSearchAPIGet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	current, ok := s.sessions.load(r)
	if !ok || !current.Authenticated {
		http.Redirect(w, r, s.basePath+"/login", http.StatusSeeOther)
		return
	}

	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if len([]rune(query)) < 2 {
		writeJSON(w, http.StatusOK, []marketdata.PanelSymbol{})
		return
	}
	results, err := s.tsetmc.SearchPanelSymbols(r.Context(), query)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, results)
}
