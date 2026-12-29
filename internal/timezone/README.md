# Local time zone search

This package searches a bundled city and IANA time zone index without network
or database access. Call `New`, then `Search(query, language)` with `en` or
`ko`. Matching is case-insensitive substring matching over English and Korean
city names, their English and Korean alternate names, and IANA time zone IDs.
An empty query returns no results. Unsupported language codes return an error.

City results include a GeoNames ID, localized display name, country, region,
and time zone. Korean names fall back to English. Time-zone-only results have
an empty city ID. Results sort by the case-folded display name using Unicode
code point order, then country, region, time zone and ID; this gives modern
Hangul syllables Korean alphabetical order. English fallback names sort among
Korean names according to the same ordering. Country and region labels are in
English, falling back to source codes when a label is unavailable.

`New` validates the time zones against Go's time zone database and skips entries
that cannot be loaded. It includes `time/tzdata` so search does not require
system-installed time zone data. Returned slices and results can be modified
without changing the searcher; a searcher can be shared between goroutines.

## Attribution and data

The bundled city data is derived from [GeoNames](https://www.geonames.org/),
licensed under [Creative Commons Attribution 4.0](https://creativecommons.org/licenses/by/4.0/).
GeoNames provides its data without warranty. The extract has been modified:
we join city, alternate-name, country, and region records, retain relevant
fields, exclude invalid or unavailable time zones, and compress the result.
Applications presenting this data should provide this attribution and license
link where users can find them. IANA time zone identifiers are taken from the
Go distribution's time zone database rather than GeoNames.

The bundled extract was generated on 2026-12-16 with Go 1.25.3 from these
GeoNames files ([source documentation](https://download.geonames.org/export/dump/readme.txt)):

| File | SHA-256 |
|---|---|
| `cities15000.zip` | `4efe97fb61cbdd968ebcda787fc310d3eeb799c4f0edf1d271bfab1f7613b2f4` |
| `alternateNamesV2.zip` | `277e2a072fd73d3d6d42b9b3cb5e96193c9c62a2fa668b24e625a00fa20a7782` |
| `countryInfo.txt` | `79f8f59ea01cbb40438bf1856dd6c2ff201f03f8fc72d0530b2646aaf603ef04` |
| `admin1CodesASCII.txt` | `2e4867f5397acb056ea26377601b57af37cb4c81399770225018e9e439e91ad3` |

GeoNames updates the source files over time; the hashes identify the snapshot
used here. Time zone identifiers were taken from Go's `lib/time/zoneinfo.zip`.
The bundled extract contains city names and English and Korean alternate names,
with country and first-level region labels joined by their GeoNames codes.
The `en` and `ko` preferred names are used when available; historical names
are retained as search aliases but not selected as display names. City entries
with unavailable time zones are excluded.

The [project README](../../README.md#refreshing-time-zone-search-data) explains
how to regenerate the bundle with the development utility in `tools/geonames`.
