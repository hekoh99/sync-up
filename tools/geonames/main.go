// Command geonames prepares the bundled search data from GeoNames downloads.
package main

import (
	"archive/zip"
	"bufio"
	"compress/gzip"
	"encoding/json"
	"flag"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	_ "time/tzdata"
)

type city struct {
	ID          string   `json:"id"`
	EnglishName string   `json:"en"`
	KoreanName  string   `json:"ko,omitempty"`
	Country     string   `json:"country"`
	Region      string   `json:"region,omitempty"`
	TimeZone    string   `json:"zone"`
	Aliases     []string `json:"aliases,omitempty"`
	englishRank int
	koreanRank  int
}

type dataset struct {
	Cities    []city   `json:"cities"`
	TimeZones []string `json:"time_zones"`
}

func main() {
	citiesPath := flag.String("cities", "", "GeoNames cities15000.zip")
	alternatesPath := flag.String("alternates", "", "GeoNames alternateNamesV2.zip")
	countriesPath := flag.String("countries", "", "GeoNames countryInfo.txt")
	regionsPath := flag.String("regions", "", "GeoNames admin1CodesASCII.txt")
	outputPath := flag.String("output", "", "output JSON gzip path")
	flag.Parse()

	if *citiesPath == "" || *alternatesPath == "" || *countriesPath == "" || *regionsPath == "" || *outputPath == "" {
		log.Fatal("all input paths and -output are required")
	}

	countries := loadLookup(*countriesPath, 0, 4)
	regions := loadLookup(*regionsPath, 0, 1)
	entries := make(map[string]*city)

	readZip(*citiesPath, "cities15000.txt", func(fields []string) {
		if len(fields) < 19 || fields[0] == "" || fields[1] == "" || fields[17] == "" {
			return
		}

		englishName := fields[2]
		if englishName == "" {
			englishName = fields[1]
		}

		country := countries[fields[8]]
		if country == "" {
			country = fields[8]
		}

		region := regions[fields[8]+"."+fields[10]]
		if region == "" && fields[10] != "00" {
			region = fields[10]
		}

		entries[fields[0]] = &city{
			ID:          fields[0],
			EnglishName: englishName,
			Country:     country,
			Region:      region,
			TimeZone:    fields[17],
			Aliases:     []string{fields[1], fields[2]},
		}
	})

	readZip(*alternatesPath, "alternateNamesV2.txt", func(fields []string) {
		if len(fields) < 4 || (fields[2] != "en" && fields[2] != "ko") || fields[3] == "" {
			return
		}

		entry := entries[fields[1]]
		if entry == nil {
			return
		}

		entry.Aliases = append(entry.Aliases, fields[3])
		if len(fields) > 7 && fields[7] == "1" {
			return
		}
		if len(fields) > 9 && fields[9] != "" {
			return
		}

		rank := 1
		if len(fields) > 4 && fields[4] == "1" {
			rank = 2
		}

		if fields[2] == "en" && rank > entry.englishRank {
			entry.EnglishName = fields[3]
			entry.englishRank = rank
		}
		if fields[2] == "ko" && rank > entry.koreanRank {
			entry.KoreanName = fields[3]
			entry.koreanRank = rank
		}
	})

	zones := loadTimeZones()
	validZones := make(map[string]bool, len(zones))
	for _, zone := range zones {
		validZones[zone] = true
	}

	data := dataset{TimeZones: zones}
	for _, entry := range entries {
		if !validZones[entry.TimeZone] {
			continue
		}

		entry.Aliases = uniqueAliases(entry.Aliases, entry.EnglishName, entry.KoreanName)
		data.Cities = append(data.Cities, *entry)
	}

	sort.Slice(data.Cities, func(left, right int) bool {
		return data.Cities[left].ID < data.Cities[right].ID
	})

	output, err := os.Create(*outputPath)
	if err != nil {
		log.Fatal(err)
	}

	writer := gzip.NewWriter(output)
	if err := json.NewEncoder(writer).Encode(data); err != nil {
		log.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		log.Fatal(err)
	}
	if err := output.Close(); err != nil {
		log.Fatal(err)
	}

	log.Printf("generated %d cities and %d time zones", len(data.Cities), len(data.TimeZones))
}

func scan(reader io.Reader, process func([]string)) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), 1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		process(strings.Split(line, "\t"))
	}
	if err := scanner.Err(); err != nil {
		log.Fatal(err)
	}
}

func readZip(path, filename string, process func([]string)) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		log.Fatal(err)
	}
	defer archive.Close()

	for _, file := range archive.File {
		if file.Name != filename {
			continue
		}

		reader, err := file.Open()
		if err != nil {
			log.Fatal(err)
		}
		scan(reader, process)
		if err := reader.Close(); err != nil {
			log.Fatal(err)
		}
		return
	}

	log.Fatalf("%s missing from %s", filename, path)
}

func loadLookup(path string, keyColumn, valueColumn int) map[string]string {
	file, err := os.Open(path)
	if err != nil {
		log.Fatal(err)
	}
	defer file.Close()

	values := make(map[string]string)
	scan(file, func(fields []string) {
		if len(fields) > valueColumn && len(fields) > keyColumn {
			values[fields[keyColumn]] = fields[valueColumn]
		}
	})

	return values
}

func loadTimeZones() []string {
	path := filepath.Join(runtime.GOROOT(), "lib", "time", "zoneinfo.zip")
	archive, err := zip.OpenReader(path)
	if err != nil {
		log.Fatal(err)
	}
	defer archive.Close()

	zones := []string{"UTC"}
	for _, file := range archive.File {
		if file.Name == "UTC" || file.Name == "Local" || strings.HasSuffix(file.Name, "/") {
			continue
		}

		if _, err := time.LoadLocation(file.Name); err == nil {
			zones = append(zones, file.Name)
		}
	}

	sort.Strings(zones)
	return zones
}

func uniqueAliases(aliases []string, englishName, koreanName string) []string {
	seen := map[string]bool{strings.ToLower(englishName): true, strings.ToLower(koreanName): true, "": true}
	result := make([]string, 0, len(aliases))

	for _, alias := range aliases {
		key := strings.ToLower(alias)
		if !seen[key] {
			seen[key] = true
			result = append(result, alias)
		}
	}

	sort.Strings(result)
	return result
}
