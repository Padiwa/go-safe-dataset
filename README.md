# go-safe-dataset

Boîte à outils pour préparer et trier des datasets multilingues (CSV / JSONL / Parquet).

Elle fournit deux outils complémentaires :

- `script/dataset_to_jsonl.sh` — convertit un fichier CSV (avec ou sans en-tête) ou Parquet en JSONL.
- `go run ./cmd/dataset-split` — détecte la langue de chaque enregistrement et éclate le fichier d'entrée en un fichier par langue.

## Prérequis

- Bash 4+ pour le script shell.
- [Go](https://go.dev/) ≥ 1.21 pour compiler/exécuter `dataset-split`.
- [DuckDB](https://duckdb.org/) (`duckdb` dans le `PATH`) **uniquement** si vous convertissez un fichier Parquet. Installation rapide :
  ```bash
  curl https://install.duckdb.org | sh
  ```

---

## `script/dataset_to_jsonl.sh`

Convertit un fichier CSV ou Parquet en JSONL. Le format est détecté automatiquement à partir de l'extension du fichier d'entrée.

### Syntaxe

```text
# CSV
./script/dataset_to_jsonl.sh [-H|--use-header] <input.csv> <delimiter> <output.jsonl>

# Parquet
./script/dataset_to_jsonl.sh <input.parquet> <output.jsonl>
```

### Options

| Option              | Description                                                                                                  |
| ------------------- | ------------------------------------------------------------------------------------------------------------ |
| `-H`, `--use-header | Utilise la première ligne comme en-tête. Les noms de colonnes deviennent les clés JSON (CSV uniquement).      |

### Comportement

- **CSV avec `-H`/`--use-header`** : chaque ligne produit un objet JSON dont les clés sont les noms de colonnes de l'en-tête. Les lignes dont le nombre de colonnes diffère de l'en-tête sont ignorées (un avertissement est affiché).
- **CSV sans en-tête** : chaque ligne est découpée autour du délimiteur fourni. Le texte avant le délimiteur devient `text`, le texte après devient `label`. Si le délimiteur n'est pas trouvé, la ligne est ignorée.
- **Parquet** : la conversion est déléguée à DuckDB (`COPY ... TO ... (FORMAT JSON)`).
- En fin de conversion, le script affiche le nombre total de lignes écrites ainsi qu'un décompte par label.

### Exemples

CSV simple (sans en-tête, séparateur `;`) :

```bash
./script/dataset_to_jsonl.sh data.csv ';' dataset_fr.jsonl
```

Sortie :

```json
{"text": "Bonjour le monde", "label": "fr"}
{"text": "Hello world", "label": "en"}
```

CSV avec en-tête (les noms de colonnes deviennent les clés JSON) :

```bash
./script/dataset_to_jsonl.sh -H data.csv ';' dataset_fr.jsonl
```

Sortie :

```json
{"prompt": "Bonjour le monde", "label": "fr"}
{"prompt": "Hello world", "label": "en"}
```

Parquet :

```bash
./script/dataset_to_jsonl.sh dataset.parquet dataset.jsonl
```

---

## `go run ./cmd/dataset-split`

Lit un ou plusieurs fichiers CSV / JSONL, détecte la langue du champ texte de chaque enregistrement (via `whatlanggo`) et écrit un fichier de sortie par langue dans le répertoire `-output-dir`.

### Syntaxe

```text
go run ./cmd/dataset-split -input PATTERN [-input PATTERN ...] -output-dir DIR [options]
```

Le motif `-input` peut être un chemin explicite ou un glob (`data/*.jsonl`). Plusieurs motifs peuvent être passés soit séparés par des virgules (`-input a.csv,b.jsonl`), soit via plusieurs occurrences du drapeau (`-input a.csv -input b.jsonl`).

### Options

| Drapeau              | Valeur par défaut | Description                                                                                          |
| -------------------- | ----------------- | ---------------------------------------------------------------------------------------------------- |
| `-input`             | *(obligatoire)*   | Motif(s) fichier ou glob. Répétable, virgules acceptées comme séparateur.                            |
| `-output-dir`        | *(obligatoire)*   | Répertoire de sortie. Un fichier par langue est créé avec le suffixe `.<lang>.<ext>`.               |
| `-text-field`        | *(auto)*          | Champ texte à utiliser. Si vide, le programme infère le champ le plus long sur un échantillon.       |
| `-delimiter`         | *(auto)*          | Délimiteur CSV : `,`, `;`, `tab`/`\t`, `\|`. Vide = auto-détection.                                 |
| `-no-header`         | `false`           | Indique que le CSV d'entrée n'a pas d'en-tête.                                                        |
| `-min-confidence`    | `0.5`             | Seuil de confiance `whatlanggo` (entre 0 et 1). En dessous, l'enregistrement est classé `unknown`.   |
| `-force`             | `false`           | Écrase les fichiers de sortie existants.                                                             |
| `-format`            | `auto`            | Format de sortie : `csv`, `jsonl` ou `auto` (détection via l'extension du fichier d'entrée).         |
| `-quiet`             | `false`           | Supprime le résumé détaillé par fichier d'entrée.                                                     |
| `-help`, `-h`        | —                 | Affiche l'aide.                                                                                      |

### Fichiers produits

Pour chaque fichier `foo.jsonl` traité avec `-output-dir out`, le programme écrit :

```text
out/foo.<lang>.jsonl
```

La langue est un code ISO 639-1 (`fr`, `en`, `de`, …). Les enregistrements dont la langue n'a pu être déterminée sont écrits dans `out/foo.unknown.jsonl`.

### Exemples

Un seul fichier JSONL :

```bash
go run ./cmd/dataset-split -input yanismiraoui_prompt_injections.jsonl -output-dir out
```

Plusieurs fichiers CSV avec en-tête et champ texte explicite :

```bash
go run ./cmd/dataset-split \
  -input "data/*.csv" \
  -output-dir out \
  -text-field prompt \
  -delimiter ';' \
  -force
```

Plusieurs entrées hétérogènes (CSV + JSONL), seuil de confiance relevé :

```bash
go run ./cmd/dataset-split \
  -input "train.csv,val.jsonl" \
  -output-dir out \
  -min-confidence 0.8 \
  -quiet
```

CSV sans en-tête, format de sortie forcé en JSONL :

```bash
go run ./cmd/dataset-split \
  -input unlabeled.csv \
  -output-dir out \
  -no-header \
  -delimiter ',' \
  -format jsonl
```
