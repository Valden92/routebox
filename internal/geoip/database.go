package geoip

import (
	"compress/gzip"
	"encoding/csv"
	"errors"
	"io"
	"net/netip"
	"slices"
)

const MaxCompressed = 16 << 20
const maxExpanded = 96 << 20

type ipRange struct {
	first, last netip.Addr
	country     string
}
type Database struct{ ranges []ipRange }

// ParseDBIP accepts the documented DB-IP Country Lite CSV format (IPv4/IPv6).
// Limits apply to decompressed data and records, not just the download size.
func ParseDBIP(input io.Reader) (*Database, error) {
	z, err := gzip.NewReader(io.LimitReader(input, MaxCompressed+1))
	if err != nil {
		return nil, errors.New("некорректный gzip GeoIP")
	}
	defer z.Close()
	limited := &io.LimitedReader{R: z, N: maxExpanded + 1}
	r := csv.NewReader(limited)
	r.FieldsPerRecord = 3
	db := &Database{}
	for {
		row, readErr := r.Read()
		if readErr == io.EOF {
			break
		}
		if readErr != nil || len(db.ranges) >= 2000000 || limited.N <= 0 {
			return nil, errors.New("некорректная или слишком большая база GeoIP")
		}
		first, firstErr := netip.ParseAddr(row[0])
		last, lastErr := netip.ParseAddr(row[1])
		if firstErr != nil || lastErr != nil || first.Is4() != last.Is4() || first.Compare(last) > 0 || !validCountry(row[2]) && row[2] != "ZZ" {
			return nil, errors.New("некорректный диапазон GeoIP")
		}
		db.ranges = append(db.ranges, ipRange{first: first, last: last, country: row[2]})
	}
	if len(db.ranges) == 0 || limited.N <= 0 {
		return nil, errors.New("пустая или слишком большая база GeoIP")
	}
	slices.SortFunc(db.ranges, func(a, b ipRange) int { return a.first.Compare(b.first) })
	for i := 1; i < len(db.ranges); i++ {
		if db.ranges[i-1].last.Compare(db.ranges[i].first) >= 0 {
			return nil, errors.New("пересекающиеся диапазоны GeoIP")
		}
	}
	return db, nil
}

func (d *Database) Country(ip netip.Addr) string {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() {
		return ""
	}
	i, found := slices.BinarySearchFunc(d.ranges, ip, func(r ipRange, ip netip.Addr) int {
		if r.last.Compare(ip) < 0 {
			return -1
		}
		if r.first.Compare(ip) > 0 {
			return 1
		}
		return 0
	})
	if !found || d.ranges[i].country == "ZZ" {
		return ""
	}
	return d.ranges[i].country
}
