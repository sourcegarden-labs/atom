# slugify

`slugify(text)` turns a title into a URL slug.

- German letters are spelled out first: `ä`→`ae`, `ö`→`oe`, `ü`→`ue`, `ß`→`ss` (capitals likewise: `Ä`→`ae`).
- Then everything is lower case.
- Letters `a`–`z` and digits `0`–`9` are kept. Every run of any other characters becomes a single `-`.
- No `-` at the start or the end.
- `slugify("Über Größe & Maß!")` returns `"ueber-groesse-mass"`.
- `slugify("")` and `slugify("!!!")` return `""`.
