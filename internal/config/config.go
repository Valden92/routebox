package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Valden92/routebox/internal/geoip"
)

const AppName = "vpn-router"

type RoutePath string

const (
	RouteDirect   RoutePath = "direct"
	RouteWork     RoutePath = "work"
	RoutePersonal RoutePath = "personal"
	RouteBlock    RoutePath = "block" // policy action; not a network interface
)

type DomainRule struct {
	ID            string        `json:"id"`
	Pattern       string        `json:"pattern"`
	Path          RoutePath     `json:"path"`
	Source        string        `json:"source"` // manual, auto, import
	Enabled       bool          `json:"enabled"`
	CreatedAt     time.Time     `json:"createdAt"`
	LastCheckedAt time.Time     `json:"lastCheckedAt,omitempty"`
	LastSuccessAt time.Time     `json:"lastSuccessAt,omitempty"`
	LastError     string        `json:"lastError,omitempty"`
	CheckCount    int           `json:"checkCount,omitempty"`
	GeoIP         *geoip.Result `json:"geoip,omitempty"`
	GeoIPDisabled bool          `json:"geoipDisabled,omitempty"`
}

type AppRule struct {
	ID          string    `json:"id"`
	ProcessName string    `json:"processName"`
	ExecPath    string    `json:"execPath,omitempty"`
	Path        RoutePath `json:"path"`
	Enabled     bool      `json:"enabled"`
}

type Subscription struct {
	ID                     string         `json:"id"`
	Name                   string         `json:"name"`
	URL                    string         `json:"url"`
	Source                 string         `json:"source,omitempty"`       // url|text|uri|ovpn|clash
	RefreshIntervalMinutes int            `json:"refreshIntervalMinutes"` // при autoRefresh; 0 = только вручную
	AutoRefresh            bool           `json:"autoRefresh"`
	CreatedAt              time.Time      `json:"createdAt,omitempty"`
	LastRefresh            time.Time      `json:"lastRefresh,omitempty"`
	SelectedNodeID         string         `json:"selectedNodeId,omitempty"`
	NodeSelectCounts       map[string]int `json:"nodeSelectCounts,omitempty"` // nodeId → число выборов
	// NodeAutoSelectWeights — вес автовыбора: успех +1, провал −1 (порядок: вес ↓, затем пинг).
	NodeAutoSelectWeights map[string]int `json:"nodeAutoSelectWeights,omitempty"`
	Enabled               bool           `json:"enabled"`
	// Метаданные провайдера (Subscription-Userinfo и др.) после fetch URL.
	TrafficUpload              int64     `json:"trafficUpload,omitempty"`
	TrafficDownload            int64     `json:"trafficDownload,omitempty"`
	TrafficTotal               int64     `json:"trafficTotal,omitempty"`
	ExpireAt                   time.Time `json:"expireAt,omitempty"`
	ProfileTitle               string    `json:"profileTitle,omitempty"`
	Announce                   string    `json:"announce,omitempty"`
	SupportURL                 string    `json:"supportUrl,omitempty"`
	ProfileUpdateIntervalHours int       `json:"profileUpdateIntervalHours,omitempty"`
	// ImportSummary — для локального импорта (.ovpn и т.п.), без HTTP-заголовков.
	ImportSummary string `json:"importSummary,omitempty"`
	// NodeCount — только в ответах API (из кэша узлов), в settings не хранится осмысленно.
	NodeCount int `json:"nodeCount,omitempty"`
}

func (s Subscription) RefreshInterval() time.Duration {
	if s.RefreshIntervalMinutes <= 0 {
		return 0
	}
	return time.Duration(s.RefreshIntervalMinutes) * time.Minute
}

// SystemVPN — профиль NetworkManager, который отслеживаем (управление только из ОС).
type SystemVPN struct {
	NMConnectionID string `json:"nmConnectionId"`
}

type PersonalVPN struct {
	ActiveSubscriptionID string `json:"activeSubscriptionId"`
	AutoConnect          bool   `json:"autoConnect"`
	Enabled              bool   `json:"enabled"`
	// TLSFragment — фрагментация TLS ClientHello (анти-DPI, аналог tlshello в мобильных клиентах).
	// nil = включено по умолчанию; поле опционально для совместимости старых settings.json.
	TLSFragment *bool `json:"tlsFragment,omitempty"`
}

// FragmentTLS — включена ли фрагментация TLS (по умолчанию да).
func (p PersonalVPN) FragmentTLS() bool {
	return p.TLSFragment == nil || *p.TLSFragment
}

// DataImportState lets the UI reconcile a completed import after a lost HTTP
// response and apply imported browser preferences exactly once.
type DataImportState struct {
	ID            string            `json:"id"`
	BackupID      string            `json:"backupId,omitempty"`
	UIPreferences map[string]string `json:"uiPreferences"`
}

type Settings struct {
	DataDir           string           `json:"-"`
	MainInterface     string           `json:"mainInterface"`
	SystemVPN         SystemVPN        `json:"systemVpn"`
	PersonalVPN       PersonalVPN      `json:"personalVpn"`
	Subscriptions     []Subscription   `json:"subscriptions"`
	DomainRules       []DomainRule     `json:"domainRules"`
	AppRules          []AppRule        `json:"appRules"`
	AutoDetectRouting bool             `json:"autoDetectRouting"`
	GeoIP             geoip.Policy     `json:"geoip"`
	SingBoxPath       string           `json:"singBoxPath"`
	SingBoxConfigPath string           `json:"singBoxConfigPath"`
	APIListen         string           `json:"apiListen"`
	Encrypted         bool             `json:"encrypted"`
	LastDataImport    *DataImportState `json:"lastDataImport,omitempty"`
}

type Store struct {
	mu        sync.RWMutex
	settings  Settings
	path      string // canonical plaintext path; never gains repeated .enc suffixes
	encrypted bool
	key       []byte // retained only in memory after unlock
	salt      []byte
}

func DefaultSettings(dataDir string) Settings {
	return Settings{
		DataDir:           dataDir,
		MainInterface:     "", // Selected from the target host at first startup.
		APIListen:         "127.0.0.1:47891",
		AutoDetectRouting: true,
		SystemVPN: SystemVPN{
			NMConnectionID: "PTsecurity",
		},
		PersonalVPN: PersonalVPN{
			AutoConnect: false,
		},
		SingBoxPath:       defaultSingBoxPath(),
		SingBoxConfigPath: filepath.Join(dataDir, "sing-box.json"),
	}
}

func defaultSingBoxPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "sing-box"
	}
	p := filepath.Join(home, ".local", "bin", "sing-box")
	if _, err := os.Stat(p); err == nil {
		return p
	}
	return "sing-box"
}

func NewStore(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{
		settings: DefaultSettings(dataDir),
		path:     filepath.Join(dataDir, "settings.json"),
	}
	if err := s.Load(); err != nil && !os.IsNotExist(err) && !errors.Is(err, ErrLocked) {
		return nil, err
	}
	return s, nil
}

// ErrLocked distinguishes encrypted settings awaiting a password from a missing file.
var ErrLocked = errors.New("config is locked; unlock required")

func (s *Store) Path() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.storagePathLocked()
}

func (s *Store) storagePathLocked() string {
	if s.encrypted {
		return s.path + ".enc"
	}
	return s.path
}

func (s *Store) IsLocked() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.encrypted && len(s.key) == 0
}

func cloneSettings(st Settings) Settings {
	st.GeoIP = st.GeoIP.Clone()
	if st.LastDataImport != nil {
		imported := *st.LastDataImport
		imported.UIPreferences = maps.Clone(imported.UIPreferences)
		st.LastDataImport = &imported
	}
	st.Subscriptions = slices.Clone(st.Subscriptions)
	for i := range st.Subscriptions {
		st.Subscriptions[i].NodeSelectCounts = maps.Clone(st.Subscriptions[i].NodeSelectCounts)
		st.Subscriptions[i].NodeAutoSelectWeights = maps.Clone(st.Subscriptions[i].NodeAutoSelectWeights)
	}
	st.DomainRules = slices.Clone(st.DomainRules)
	for i := range st.DomainRules {
		if st.DomainRules[i].GeoIP != nil {
			result := st.DomainRules[i].GeoIP.Clone()
			st.DomainRules[i].GeoIP = &result
		}
	}
	st.AppRules = slices.Clone(st.AppRules)
	if st.PersonalVPN.TLSFragment != nil {
		v := *st.PersonalVPN.TLSFragment
		st.PersonalVPN.TLSFragment = &v
	}
	return st
}

func (s *Store) Get() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneSettings(s.settings)
}

func (s *Store) Update(fn func(*Settings)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.encrypted && len(s.key) == 0 {
		return ErrLocked
	}
	candidate := cloneSettings(s.settings)
	fn(&candidate)
	candidate.DataDir = s.settings.DataDir
	candidate.Encrypted = s.encrypted
	// The callback may retain references or install caller-owned slices/maps.
	committed := cloneSettings(candidate)
	if err := s.saveLocked(committed); err != nil {
		return err
	}
	s.settings = committed
	return nil
}

func (s *Store) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	enc, err := os.ReadFile(s.path + ".enc")
	switch {
	case err == nil:
		if len(s.key) == 0 {
			s.encrypted = true
			s.settings.Encrypted = true
			return ErrLocked
		}
		var blob encryptedBlob
		if err = json.Unmarshal(enc, &blob); err != nil {
			return err
		}
		if !bytes.Equal(blob.Salt, s.salt) {
			return errors.New("encrypted config key changed; reopen store to unlock")
		}
		b, decryptErr := decrypt(blob, s.key)
		if decryptErr != nil {
			return decryptErr
		}
		st, decodeErr := s.decodeSettings(b, true)
		if decodeErr != nil {
			return decodeErr
		}
		s.settings = st
		return nil
	case !os.IsNotExist(err):
		return err
	case s.encrypted:
		return err // Never fall back to a plaintext copy of an encrypted store.
	}
	b, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	st, err := s.decodeSettings(b, false)
	if err != nil {
		return err
	}
	s.settings = st
	return nil
}

// decodeSettings is shared by plaintext and encrypted loads (caller holds mu).
// Legacy defaultPath is ignored and disappears on the next save: the effective
// fallback has always been direct, so loading old settings must not change it.
func (s *Store) decodeSettings(b []byte, encrypted bool) (Settings, error) {
	st := Settings{AutoDetectRouting: true}
	if err := json.Unmarshal(b, &st); err != nil {
		return Settings{}, err
	}
	if st.SystemVPN.NMConnectionID == "" {
		var legacy struct {
			WorkVPN SystemVPN `json:"workVpn"`
		}
		if json.Unmarshal(b, &legacy) == nil {
			st.SystemVPN = legacy.WorkVPN
		}
	}
	st.DataDir = s.settings.DataDir
	st.Encrypted = encrypted
	if st.APIListen == "" {
		st.APIListen = DefaultSettings(st.DataDir).APIListen
	}
	if st.SingBoxConfigPath == "" {
		st.SingBoxConfigPath = filepath.Join(st.DataDir, "sing-box.json")
	}
	if st.SingBoxPath == "" {
		st.SingBoxPath = defaultSingBoxPath()
	}
	return st, nil
}

func (s *Store) saveLocked(st Settings) error {
	if s.encrypted && len(s.key) == 0 {
		return ErrLocked
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if s.encrypted {
		blob, err := encrypt(b, s.key, s.salt)
		if err != nil {
			return err
		}
		b, err = json.Marshal(blob)
		if err != nil {
			return err
		}
	}
	return writeAtomic(s.storagePathLocked(), b)
}

// SavePlain preserves an already enabled encryption mode; it cannot downgrade it.
func (s *Store) SavePlain() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(s.settings)
}

// Write in the same directory so rename atomically replaces the old complete file.
func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
