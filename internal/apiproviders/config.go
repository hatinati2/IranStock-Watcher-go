package apiproviders

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	BrsAPICodal          = "brsapi_codal"
	CodalSearch          = "codal_search"
	TSETMCPreparedSymbol = "tsetmc_prepared_symbol"
	TSETMCPreparedGlobal = "tsetmc_prepared_global"
)

var AllCodalProviders = []string{
	BrsAPICodal,
	CodalSearch,
	TSETMCPreparedSymbol,
	TSETMCPreparedGlobal,
}

const (
	DefaultOrder   = "brsapi_codal,codal_search,tsetmc_prepared_symbol,tsetmc_prepared_global"
	DefaultEnabled = "codal_search,tsetmc_prepared_symbol,tsetmc_prepared_global"
	DefaultPages   = 10
)

type Settings struct {
	Order         []string
	Enabled       []string
	BrsAPIKey     string
	PagesPerCycle int
}

func FromValues(values map[string]string) (Settings, error) {
	orderRaw := strings.TrimSpace(values["codal_provider_order"])
	if orderRaw == "" {
		orderRaw = DefaultOrder
	}
	enabledRaw := strings.TrimSpace(values["codal_provider_enabled"])
	if enabledRaw == "" {
		enabledRaw = DefaultEnabled
	}
	order, err := parseProviderList(orderRaw)
	if err != nil {
		return Settings{}, fmt.Errorf("ترتیب منابع کدال معتبر نیست: %w", err)
	}
	enabled, err := parseProviderList(enabledRaw)
	if err != nil {
		return Settings{}, fmt.Errorf("فهرست منابع فعال کدال معتبر نیست: %w", err)
	}
	key, err := ValidateAPIKey(values["brsapi_api_key"])
	if err != nil {
		return Settings{}, err
	}
	pages := DefaultPages
	if raw := strings.TrimSpace(values["brsapi_pages_per_cycle"]); raw != "" {
		pages, err = strconv.Atoi(raw)
		if err != nil || pages < 2 || pages > 100 {
			return Settings{}, errors.New("تعداد صفحات BrsApi باید بین ۲ تا ۱۰۰ باشد.")
		}
	}
	return Validate(Settings{
		Order: order, Enabled: enabled, BrsAPIKey: key, PagesPerCycle: pages,
	})
}

func Validate(settings Settings) (Settings, error) {
	if len(settings.Order) != len(AllCodalProviders) {
		return Settings{}, errors.New("اولویت‌ها باید برای هر چهار منبع دقیقاً یک‌بار تعیین شوند.")
	}
	seen := make(map[string]bool, len(settings.Order))
	for _, id := range settings.Order {
		if !isKnown(id) || seen[id] {
			return Settings{}, errors.New("منبع ناشناخته یا اولویت تکراری وجود دارد.")
		}
		seen[id] = true
	}
	if len(settings.Enabled) == 0 {
		return Settings{}, errors.New("حداقل یک منبع کدال باید فعال باشد.")
	}
	enabledSeen := make(map[string]bool, len(settings.Enabled))
	for _, id := range settings.Enabled {
		if !isKnown(id) || enabledSeen[id] {
			return Settings{}, errors.New("فهرست منابع فعال شامل منبع ناشناخته یا تکراری است.")
		}
		enabledSeen[id] = true
	}
	if settings.PagesPerCycle < 2 || settings.PagesPerCycle > 100 {
		return Settings{}, errors.New("تعداد صفحات BrsApi باید بین ۲ تا ۱۰۰ باشد.")
	}
	key, err := ValidateAPIKey(settings.BrsAPIKey)
	if err != nil {
		return Settings{}, err
	}
	settings.BrsAPIKey = key
	if enabledSeen[BrsAPICodal] && key == "" {
		return Settings{}, errors.New("برای فعال‌کردن BrsApi ابتدا کلید API را ثبت کنید.")
	}
	return settings, nil
}

func ValidateAPIKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return "", nil
	}
	if len(key) > 512 {
		return "", errors.New("کلید BrsApi بیش از حد طولانی است.")
	}
	for _, r := range key {
		if r < 33 || r > 126 || strings.ContainsRune("\"#'\\", r) {
			return "", errors.New("قالب کلید BrsApi معتبر نیست.")
		}
	}
	return key, nil
}

func (s Settings) EnabledProvider(id string) bool {
	for _, enabled := range s.Enabled {
		if enabled == id {
			return true
		}
	}
	return false
}

func (s Settings) OrderedEnabled() []string {
	result := make([]string, 0, len(s.Enabled))
	for _, id := range s.Order {
		if s.EnabledProvider(id) {
			result = append(result, id)
		}
	}
	return result
}

func (s Settings) OrderValue() string {
	return strings.Join(s.Order, ",")
}

func (s Settings) EnabledValue() string {
	return strings.Join(s.Enabled, ",")
}

func parseProviderList(raw string) ([]string, error) {
	parts := strings.Split(raw, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		id := strings.TrimSpace(part)
		if id == "" || !isKnown(id) {
			return nil, errors.New("شناسهٔ منبع معتبر نیست.")
		}
		for _, existing := range result {
			if existing == id {
				return nil, errors.New("منبع تکراری مجاز نیست.")
			}
		}
		result = append(result, id)
	}
	return result, nil
}

func isKnown(id string) bool {
	for _, known := range AllCodalProviders {
		if id == known {
			return true
		}
	}
	return false
}
