package geoip

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

type Info struct {
	Provider    string    `json:"provider"`
	Release     string    `json:"release,omitempty"`
	InstalledAt time.Time `json:"installedAt,omitempty"`
	SHA256      string    `json:"sha256,omitempty"`
	Ready       bool      `json:"ready"`
	Stale       bool      `json:"stale"`
	Reason      string    `json:"reason,omitempty"`
}
type envelope struct {
	Info Info   `json:"info"`
	Data []byte `json:"data"`
}
type Manager struct {
	mu       sync.Mutex
	updateMu sync.Mutex
	path     string
	loaded   bool
	db       *Database
	info     Info
	client   *http.Client // optional instance-local transport for component tests
}

func NewManager(dataDir string) *Manager {
	return &Manager{path: filepath.Join(dataDir, "geoip-country.json"), info: Info{Provider: "DB-IP Country Lite"}}
}

func (m *Manager) loadLocked() {
	if m.loaded {
		return
	}
	m.loaded = true
	f, err := os.Open(m.path)
	if err != nil {
		m.info.Reason = "База стран не установлена"
		return
	}
	defer f.Close()
	var saved envelope
	if json.NewDecoder(io.LimitReader(f, 24<<20)).Decode(&saved) != nil || len(saved.Data) > MaxCompressed {
		m.info.Reason = "Не удалось прочитать базу стран"
		return
	}
	db, err := ParseDBIP(bytes.NewReader(saved.Data))
	sum := sha256.Sum256(saved.Data)
	if err != nil || saved.Info.SHA256 != hex.EncodeToString(sum[:]) {
		m.info.Reason = "База стран повреждена"
		return
	}
	m.db, m.info = db, saved.Info
}

func (m *Manager) Info() Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadLocked()
	info := m.info
	release, err := time.Parse("2006-01", info.Release)
	info.Stale = err != nil || time.Since(release) > 93*24*time.Hour || release.After(time.Now())
	info.Ready = m.db != nil && !info.Stale
	if m.db != nil && info.Stale {
		info.Reason = "База стран устарела — обновите её"
	}
	return info
}

// The only outbound requests download a public database after an explicit click.
// Hostnames under analysis are resolved locally and never sent to DB-IP.
func (m *Manager) Update(ctx context.Context) (Info, error) {
	m.updateMu.Lock()
	defer m.updateMu.Unlock()
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 90 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || req.URL.Host != "download.db-ip.com" || len(via) > 3 {
			return errors.New("неожиданный адрес базы GeoIP")
		}
		return nil
	}}
	if m.client != nil {
		client = m.client
	}
	var data []byte
	var release string
	for months := 0; months < 2; months++ {
		now := time.Now().UTC()
		release = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -months, 0).Format("2006-01")
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://download.db-ip.com/free/dbip-country-lite-"+release+".csv.gz", nil)
		if err != nil {
			return Info{}, err
		}
		req.Header.Set("Accept-Encoding", "identity")
		res, err := client.Do(req)
		if err != nil {
			return Info{}, errors.New("не удалось скачать базу стран")
		}
		if res.StatusCode == 404 && months == 0 {
			res.Body.Close()
			continue
		}
		if res.StatusCode != 200 {
			res.Body.Close()
			return Info{}, fmt.Errorf("источник базы стран вернул HTTP %d", res.StatusCode)
		}
		data, err = io.ReadAll(io.LimitReader(res.Body, MaxCompressed+1))
		res.Body.Close()
		if err != nil || len(data) > MaxCompressed {
			return Info{}, errors.New("не удалось прочитать базу допустимого размера")
		}
		break
	}
	db, err := ParseDBIP(bytes.NewReader(data))
	if err != nil {
		return Info{}, err
	}
	if err = ctx.Err(); err != nil {
		return Info{}, err
	}
	sum := sha256.Sum256(data)
	info := Info{Provider: "DB-IP Country Lite", Release: release, InstalledAt: time.Now().UTC(), SHA256: hex.EncodeToString(sum[:]), Ready: true}
	encoded, err := json.Marshal(envelope{Info: info, Data: data})
	if err != nil {
		return Info{}, err
	}
	f, err := os.CreateTemp(filepath.Dir(m.path), ".geoip-*")
	if err != nil {
		return Info{}, err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(encoded); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), m.path)
	}
	if err != nil {
		return Info{}, err
	}
	m.mu.Lock()
	m.db, m.info, m.loaded = db, info, true
	m.mu.Unlock()
	return info, nil
}

func (m *Manager) Resolve(ctx context.Context, host string) Result {
	r := Result{Countries: []string{}, Addresses: []string{}, CheckedAt: time.Now().UTC()}
	info := m.Info()
	r.Release = info.Release
	if !info.Ready {
		r.Reason = info.Reason
		return r
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 || len(ips) > 64 {
		r.Reason = "Не удалось однозначно определить адреса сайта"
		return r
	}
	m.mu.Lock()
	db := m.db
	release := m.info.Release
	m.mu.Unlock()
	r.Release = release
	r.Complete = true
	for _, ip := range ips {
		r.Addresses = append(r.Addresses, ip.String())
		country := db.Country(ip)
		if country == "" {
			r.Complete = false
		} else {
			r.Countries = append(r.Countries, country)
		}
	}
	slices.Sort(r.Countries)
	r.Countries = slices.Compact(r.Countries)
	slices.Sort(r.Addresses)
	r.Addresses = slices.Compact(r.Addresses)
	if !r.Complete {
		r.Reason = "Для части адресов страна неизвестна"
	} else if len(r.Countries) > 1 {
		r.Reason = "У адресов сайта разные страны; учитываются запреты каждой страны"
	}
	return r
}
