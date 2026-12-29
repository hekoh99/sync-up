package timezone

import (
	"strings"
	"testing"
	"time"
)

func TestSearchBundledCitiesAndTimeZones(t *testing.T) {
	searcher, err := New()
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		query    string
		language string
		cityID   string
		zone     string
		country  string
		region   string
	}{
		{name: "English city", query: "tOrOnTo", language: "en", cityID: "6167865", zone: "America/Toronto", country: "Canada", region: "Ontario"},
		{name: "Korean city", query: "서울", language: "ko", cityID: "1835848", zone: "Asia/Seoul", country: "South Korea", region: "Seoul"},
		{name: "IANA zone without a city", query: "etc/gmt+5", language: "en", zone: "Etc/GMT+5"},
		{name: "UTC", query: "utc", language: "en", zone: "UTC"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			results, err := searcher.Search(testCase.query, testCase.language)
			if err != nil {
				t.Fatal(err)
			}

			for _, result := range results {
				if result.CityID == testCase.cityID && result.TimeZone == testCase.zone &&
					result.Country == testCase.country && result.Region == testCase.region {
					if _, err := time.LoadLocation(result.TimeZone); err != nil {
						t.Fatalf("invalid time zone %q: %v", result.TimeZone, err)
					}
					return
				}
			}

			t.Fatalf("no expected result for %q", testCase.query)
		})
	}
}

func TestSearchDisambiguatesCitiesAndOrdersNames(t *testing.T) {
	searcher, err := New()
	if err != nil {
		t.Fatal(err)
	}

	results, err := searcher.Search("springfield", "en")
	if err != nil {
		t.Fatal(err)
	}

	regions := make(map[string]bool)
	for _, result := range results {
		if result.Name == "Springfield" && result.Country == "United States" {
			regions[result.Region] = true
		}
	}
	if !regions["Illinois"] || !regions["Missouri"] {
		t.Fatalf("Springfield regions missing: %v", regions)
	}

	searcher = &Searcher{cities: []city{
		{ID: "1", EnglishName: "Daejeon", KoreanName: "대전", TimeZone: "Asia/Seoul", Aliases: []string{"test"}},
		{ID: "2", EnglishName: "Seoul", KoreanName: "서울", TimeZone: "Asia/Seoul", Aliases: []string{"test"}},
		{ID: "3", EnglishName: "Busan", KoreanName: "부산", TimeZone: "Asia/Seoul", Aliases: []string{"test"}},
		{ID: "4", EnglishName: "A city", TimeZone: "Asia/Seoul", Aliases: []string{"test"}},
	}}

	results, err = searcher.Search("TEST", "ko")
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"A city", "대전", "부산", "서울"}
	if len(results) != len(want) {
		t.Fatalf("got %d results, want %d", len(results), len(want))
	}
	for index, name := range want {
		if results[index].Name != name {
			t.Fatalf("result %d = %q, want %q", index, results[index].Name, name)
		}
	}
}

func TestSearchEmptyInvalidLanguageAndIsolation(t *testing.T) {
	searcher, err := New()
	if err != nil {
		t.Fatal(err)
	}

	results, err := searcher.Search("  ", "en")
	if err != nil || len(results) != 0 {
		t.Fatalf("empty search = %v, %v", results, err)
	}
	if _, err := searcher.Search("city", "fr"); err == nil {
		t.Fatal("unsupported language accepted")
	}

	results, err = searcher.Search("America/Toronto", "en")
	if err != nil || len(results) == 0 {
		t.Fatalf("zone search = %v, %v", results, err)
	}
	results[0].Name = "modified"

	again, err := searcher.Search("america/toronto", "en")
	if err != nil || len(again) == 0 || strings.EqualFold(again[0].Name, "modified") {
		t.Fatal("modifying results affected future searches")
	}
}
