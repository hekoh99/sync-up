// Package timezone provides local city and IANA time zone search.
package timezone

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	_ "time/tzdata"
)

//go:embed data/geonames.json.gz
var embeddedData []byte

type city struct {
	ID          string   `json:"id"`
	EnglishName string   `json:"en"`
	KoreanName  string   `json:"ko,omitempty"`
	Country     string   `json:"country"`
	Region      string   `json:"region,omitempty"`
	TimeZone    string   `json:"zone"`
	Aliases     []string `json:"aliases,omitempty"`
}

type dataset struct {
	Cities    []city   `json:"cities"`
	TimeZones []string `json:"time_zones"`
}

// Result describes a city or, when CityID is empty, an IANA time zone.
type Result struct {
	CityID   string
	Name     string
	Country  string
	Region   string
	TimeZone string
}

// Searcher holds the local search index and is safe for concurrent use.
type Searcher struct {
	cities    []city
	timeZones []string
}

// New loads the bundled GeoNames extract. It performs no network or database access.
func New() (*Searcher, error) {
	reader, err := gzip.NewReader(bytes.NewReader(embeddedData))
	if err != nil {
		return nil, fmt.Errorf("open time zone search data: %w", err)
	}
	defer reader.Close()

	var data dataset
	if err := json.NewDecoder(reader).Decode(&data); err != nil {
		return nil, fmt.Errorf("decode time zone search data: %w", err)
	}

	validZones := make(map[string]bool)
	for _, zone := range data.TimeZones {
		if zone == "" || zone == "Local" {
			continue
		}

		if _, err := time.LoadLocation(zone); err == nil {
			validZones[zone] = true
		}
	}

	searcher := &Searcher{}
	for _, zone := range data.TimeZones {
		if validZones[zone] {
			searcher.timeZones = append(searcher.timeZones, zone)
		}
	}

	for _, entry := range data.Cities {
		if validZones[entry.TimeZone] {
			searcher.cities = append(searcher.cities, entry)
		}
	}

	return searcher, nil
}

// Search returns case-insensitive substring matches in English or Korean.
// Language must be "en" or "ko". An empty query returns no results.
// City names use Korean when available for "ko", and English otherwise.
func (s *Searcher) Search(query, language string) ([]Result, error) {
	if language != "en" && language != "ko" {
		return nil, fmt.Errorf("unsupported search language %q", language)
	}

	term := strings.ToLower(strings.TrimSpace(query))
	results := make([]Result, 0)
	if term == "" {
		return results, nil
	}

	for _, entry := range s.cities {
		if !matchesCity(entry, term) {
			continue
		}

		name := entry.EnglishName
		if language == "ko" && entry.KoreanName != "" {
			name = entry.KoreanName
		}

		results = append(results, Result{
			CityID:   entry.ID,
			Name:     name,
			Country:  entry.Country,
			Region:   entry.Region,
			TimeZone: entry.TimeZone,
		})
	}

	for _, zone := range s.timeZones {
		if strings.Contains(strings.ToLower(zone), term) {
			results = append(results, Result{Name: zone, TimeZone: zone})
		}
	}

	sort.Slice(results, func(left, right int) bool {
		first := results[left]
		second := results[right]

		firstName := strings.ToLower(first.Name)
		secondName := strings.ToLower(second.Name)
		if firstName != secondName {
			return firstName < secondName
		}
		if first.Country != second.Country {
			return first.Country < second.Country
		}
		if first.Region != second.Region {
			return first.Region < second.Region
		}
		if first.TimeZone != second.TimeZone {
			return first.TimeZone < second.TimeZone
		}

		return first.CityID < second.CityID
	})

	return results, nil
}

func matchesCity(entry city, term string) bool {
	if strings.Contains(strings.ToLower(entry.EnglishName), term) ||
		strings.Contains(strings.ToLower(entry.KoreanName), term) {
		return true
	}

	for _, alias := range entry.Aliases {
		if strings.Contains(strings.ToLower(alias), term) {
			return true
		}
	}

	return false
}
