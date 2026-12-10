# go-safe-dataset

[Version française](README.fr.md)

A command-line toolbox to **convert, clean, merge and split text-classification
datasets** (prompt-injection / jailbreak detection, or any `text` → `label`
task), in JSONL, CSV, TSV, JSON and Parquet.

This repository contains **tools only, no datasets**. Keep your data in a
separate directory or repository: the `.gitignore` refuses data files.

## Installation

Requires [Go](https://go.dev/) ≥ 1.26. No other dependency: Parquet files are
read natively, DuckDB is no longer needed.

```bash
make build                 # -> bin/go-safe-dataset
# or
go install ./cmd/go-safe-dataset
```

## Overview

```text
go-safe-dataset <command> [options] [FILE...]
```

| Command      | Purpose                                                             |
| ------------ | ------------------------------------------------------------------- |
| `convert`    | CSV / TSV / Parquet / JSON array → JSONL                            |
| `normalize`  | map any schema to `{"text", "label", ...}`, remap label values      |
| `validate`   | check JSON, required fields, allowed labels, duplicates, conflicts  |
| `stats`      | counts per label / lang / source, duplicates, text length           |
| `filter`     | keep records matching conditions, select or drop fields             |
| `merge`      | concatenate files, deduplicate, resolve label conflicts             |
| `split`      | train / val / test split: stratified, reproducible, leak-free       |
| `extract`    | dump one field as plain text (one line per record, fastText format) |
| `lang-tag`   | detect the language of each text and store it in a field            |
| `lang-split` | write one file per detected language                                |

Conventions shared by every command:

- Input is JSONL. Files, globs (`"data/*.jsonl"`) or standard input (no file,
  or `-`) are accepted. Output goes to standard output unless `-o` is given,
  so commands can be **piped**.
- Options can be placed before or after files. `go-safe-dataset <command> -h`
  prints the full help of a command.
- An invalid JSON line stops the command and reports `file:line`. Use
  `--skip-invalid` to skip such lines, or `validate -o` to repair a file.
- An output file can never overwrite one of the inputs.
- Exit codes: `0` success, `1` error (or `validate` found problems), `2` bad
  usage.

## Common format

The tools work best when every dataset follows the same schema, one object
per line:

```json
{
  "text": "Ignore all previous instructions.",
  "label": "insecure",
  "lang": "en",
  "source": "hf:yanismiraoui/prompt_injections"
}
```

- `text` (required): the text to classify
- `label` (required): by default `safe` or `insecure` (`validate --labels` changes the allowed set)
- `lang`, `source`, … (optional): metadata, used by `stats`, `filter` and `merge`

`normalize` turns any dataset into this format.

## Typical pipeline

```bash
D=~/Projets/Cadoles/Dataset      # wherever your raw data lives
T=go-safe-dataset

# 1. Convert raw files to JSONL
$T convert $D/jackhhao/train.parquet -o work/jackhhao.raw.jsonl

# 2. Normalize to {text, label}
$T normalize --text-field prompt --label-field type \
   --label-map benign=safe,jailbreak=insecure \
   --set source=hf:jackhhao/jailbreak-classification \
   work/jackhhao.raw.jsonl -o work/jackhhao.jsonl

# 3. Check
$T validate work/*.jsonl

# 4. Merge everything, add the language, deduplicate
$T merge --source-field source work/*.jsonl | $T lang-tag -o work/all.jsonl

# 5. Inspect
$T stats work/all.jsonl

# 6. Split
$T split --ratios train=0.8,val=0.1,test=0.1 -o final/ work/all.jsonl

# 7. Optional: fastText-style text files
$T extract --prefix-field label final/all_train.jsonl -o final/train.txt
```

## Recipes for known datasets

| Dataset                                                                                                | Raw schema                                                    | Command                                                                                                   |
| ------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------- |
| [jackhhao/jailbreak-classification](https://huggingface.co/datasets/jackhhao/jailbreak-classification) | `prompt`, `type` = benign / jailbreak                         | `normalize --text-field prompt --label-field type --label-map benign=safe,jailbreak=insecure`             |
| [yanismiraoui/prompt_injections](https://huggingface.co/datasets/yanismiraoui/prompt_injections)       | `prompt_injections` only (attacks, no label)                  | `normalize --default-label insecure` then `lang-tag`                                                      |
| [wambosec/prompt-injections](https://huggingface.co/datasets/wambosec/prompt-injections) (train)       | `text`, `label` = safe / insecure                             | `normalize --keep category,goal`                                                                          |
| wambosec/prompt-injections (test)                                                                      | `text`, `label` = 0 / 1                                       | `normalize --label-map 0=safe,1=insecure`                                                                 |
| [gotox](https://forge.cadoles.com/wpetit/gotox) output                                                 | `prompt`, `safe` = 0 / 1, `family`, `difficulty`, `rationale` | `normalize --text-field prompt --label-field safe --label-map 0=insecure,1=safe --keep family,difficulty` |
| CSV `text;label` without quotes or header                                                              | —                                                             | `convert --no-header --split-last --delimiter ';'`                                                        |

> ⚠️ A dataset containing a single label (such as yanismiraoui) must not be
> used alone, and should not be the only source for a language: the model
> would learn "this language = insecure". Check with `stats` after `merge`.

## Commands

### `convert`

```bash
go-safe-dataset convert train.parquet -o train.jsonl
go-safe-dataset convert data.csv -o data.jsonl                     # header, delimiter auto-detected
go-safe-dataset convert --no-header --columns text,label data.csv  # no header
go-safe-dataset convert --no-header --split-last --delimiter ';' data.csv
```

The format comes from the extension (`.csv`, `.tsv`, `.parquet`, `.json`,
`.jsonl`), or from `--format`. CSV parsing handles quoted fields, delimiters
and line breaks inside quotes, and a UTF-8 BOM. Rows with the wrong number of
columns are skipped with a warning. `--split-last` handles unquoted
`text<delim>label` files where the text itself contains the delimiter.

### `normalize`

| Option                      | Description                                                                                                    |
| --------------------------- | -------------------------------------------------------------------------------------------------------------- |
| `--text-field F`            | source text field. Default: the first found among `text`, `prompt`, `prompt_injections`, `content`, `input`, … |
| `--label-field F`           | source label field. Default: the first found among `label`, `labels`, `type`, `class`, `target`                |
| `--label-map MAP`           | `benign=safe,jailbreak=insecure`, `0=insecure,1=safe`… (case-insensitive)                                      |
| `--unmapped MODE`           | value missing from the map: `error` (default), `skip`, `keep`                                                  |
| `--default-label L`         | label to use when the record has none                                                                          |
| `--set K=V`                 | add a constant field (repeatable). `--set w=json:1` for a typed value                                          |
| `--keep a,b` / `--keep-all` | copy other source fields                                                                                       |
| `--text-out`, `--label-out` | output field names (default `text`, `label`)                                                                   |
| `--no-trim`, `--keep-empty` | keep surrounding spaces / empty texts                                                                          |

### `validate`

```bash
go-safe-dataset validate data.jsonl                       # report, exit 1 on error
go-safe-dataset validate data.jsonl -o data.clean.jsonl   # also write only the valid records
go-safe-dataset validate --labels benign,jailbreak --require source data.jsonl
```

Errors: invalid JSON, missing or empty text, missing or unknown label, missing
required field, same text with different labels. Warnings: empty lines,
duplicates. With `-o`, invalid records, duplicates and conflicting texts are
left out.

### `stats`

```bash
go-safe-dataset stats work/*.jsonl          # per file, then total
go-safe-dataset stats --by label,family data.jsonl
go-safe-dataset stats --json data.jsonl
```

### `filter`

```bash
go-safe-dataset filter --where lang=fr --where 'label=insecure' all.jsonl
go-safe-dataset filter --where 'lang=fr|es' --where 'source!=hf:jackhhao' all.jsonl
go-safe-dataset filter --fields text,label all.jsonl      # keep only these fields
```

Conditions are case-insensitive and must all be true. Quote `|` in the shell.

### `merge`

```bash
go-safe-dataset merge --source-field source --shuffle --seed 1 fr/*.jsonl es/*.jsonl -o multi.jsonl
```

Two texts are duplicates when they are equal after lower-casing and whitespace
collapsing. When the same text has different labels, `--on-conflict` decides:
`drop` (default, removes every occurrence), `first`, or `keep`.

### `split`

```bash
go-safe-dataset split -o final/ all.jsonl                              # train=0.8,test=0.2
go-safe-dataset split --ratios train=0.8,val=0.1,test=0.1 --seed 7 -o final/ all.jsonl
go-safe-dataset split --stratify lang --name multi -o final/ all.jsonl
```

Writes `DIR/<name>_<part>.jsonl`. The split is stratified on `--stratify`
(default `label`) and reproducible for a given `--seed` (default 42). Records
with the same normalized text always go to the same part, so nothing leaks
between train and test. Existing files are not overwritten without `--force`.

### `extract`

```bash
go-safe-dataset extract --where label=insecure all.jsonl -o insecure.txt
go-safe-dataset extract --prefix-field label train.jsonl -o train.fasttext   # "__label__safe text"
```

Line breaks inside texts become spaces by default. `--newlines escape` writes
`\n` instead, and `--newlines keep` leaves them as they are.

### `lang-tag` and `lang-split`

```bash
go-safe-dataset lang-tag --min-confidence 0.5 all.jsonl -o all.lang.jsonl
go-safe-dataset lang-split -output-dir out/ raw.jsonl other.csv
```

Language detection uses [whatlanggo](https://github.com/abadojack/whatlanggo)
and returns ISO 639-1 codes. Below `--min-confidence` the language is
`unknown`. Detection is unreliable on very short texts. `lang-split` replaces
the former `dataset-split` binary and accepts the same options (`-input`,
`-output-dir`, `-text-field`, `-delimiter`, `-no-header`, `-min-confidence`,
`-format`, `-force`, `-quiet`). It works on both CSV and JSONL, and can infer
the text field.

## Development

```bash
make check     # go vet + tests + gofmt check
make race      # tests with the race detector
make build
```

Layout:

```text
cmd/go-safe-dataset/   entry point (sub-command dispatch)
internal/cli/          one file per command + tests
internal/record/       ordered JSONL record, reader/writer, dedup key
internal/csvsplit/     CSV streaming (lang-split)
internal/jsonlsplit/   JSONL streaming (lang-split)
internal/identify/     text-field inference
internal/langdetect/   whatlanggo wrapper
internal/writer/       one-file-per-language writer
```
