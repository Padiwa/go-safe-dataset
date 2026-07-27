#!/usr/bin/env bash
#
# csv_to_jsonl.sh
# Convertit un fichier CSV ou Parquet en JSONL
#
# Usage CSV:     ./csv_to_jsonl.sh [-H|--use-header] <input.csv> <delimiter> <output.jsonl>
# Usage Parquet: ./csv_to_jsonl.sh <input.parquet> <output.jsonl>
#
#   -H, --use-header   Utilise les noms de colonnes de l'en-tête comme clés JSON
#                       (uniquement pour CSV ; ignoré pour Parquet)

set -euo pipefail

USE_HEADER=false

ARGS=()
for arg in "$@"; do
    case "$arg" in
        -H|--use-header)
            USE_HEADER=true
            ;;
        *)
            ARGS+=("$arg")
            ;;
    esac
done

# --- Détection du type de fichier à partir du premier argument positionnel ---
if [ ${#ARGS[@]} -lt 1 ]; then
    echo "Usage CSV:     $0 [-H|--use-header] <input.csv> <delimiter> <output.jsonl>"
    echo "Usage Parquet: $0 <input.parquet> <output.jsonl>"
    exit 1
fi

INPUT_FILE="${ARGS[0]}"
EXT="${INPUT_FILE##*.}"
EXT_LOWER="$(echo "$EXT" | tr '[:upper:]' '[:lower:]')"

if [ ! -f "$INPUT_FILE" ]; then
    echo "Erreur : le fichier '$INPUT_FILE' n'existe pas."
    exit 1
fi

# ============================================================
# --- Cas Parquet : 2 arguments seulement (input, output) ---
# ============================================================
if [ "$EXT_LOWER" = "parquet" ]; then

    if [ ${#ARGS[@]} -ne 2 ]; then
        echo "Usage Parquet: $0 <input.parquet> <output.jsonl>"
        exit 1
    fi

    OUTPUT_FILE="${ARGS[1]}"
    OUTPUT_DIR=$(dirname "$OUTPUT_FILE")
    mkdir -p "$OUTPUT_DIR"

    if ! command -v duckdb &> /dev/null; then
        echo "Erreur : DuckDB n'est pas installé."
        echo "Installation : curl https://install.duckdb.org | sh"
        exit 1
    fi

    echo "Fichier Parquet détecté : conversion via DuckDB..."

    duckdb -c "
        COPY (SELECT * FROM read_parquet('${INPUT_FILE}'))
        TO '${OUTPUT_FILE}' (FORMAT JSON);
    "

    line_count=$(wc -l < "$OUTPUT_FILE")
    echo "Conversion terminée : $line_count lignes écrites dans '$OUTPUT_FILE'"
    exit 0
fi

# ============================================================
# --- Cas CSV : 3 arguments (input, delimiter, output) ---
# ============================================================

if [ ${#ARGS[@]} -ne 3 ]; then
    echo "Usage CSV: $0 [-H|--use-header] <input.csv> <delimiter> <output.jsonl>"
    echo "Exemple: $0 data.csv ';' dataset_fr.jsonl"
    echo "Exemple avec en-tête dynamique: $0 -H data.csv ';' dataset_fr.jsonl"
    exit 1
fi

DELIMITER="${ARGS[1]}"
OUTPUT_FILE="${ARGS[2]}"

OUTPUT_DIR=$(dirname "$OUTPUT_FILE")
mkdir -p "$OUTPUT_DIR"

# --- Fonction d'échappement JSON ---
json_escape() {
    local s="$1"
    s="${s//\\/\\\\}"
    s="${s//\"/\\\"}"
    s="${s//$'\t'/\\t}"
    s="${s//$'\r'/\\r}"
    s="${s//$'\n'/\\n}"
    printf '%s' "$s"
}

trim() {
    local s="$1"
    s="$(echo -n "$s" | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//')"
    printf '%s' "$s"
}

# --- Conversion CSV ---
> "$OUTPUT_FILE"

line_count=0
declare -A labels_count
declare -a headers=()

first_line=true

while IFS= read -r line || [ -n "$line" ]; do
    if [ -z "${line// }" ]; then
        continue
    fi

    if $first_line; then
        first_line=false
        if $USE_HEADER; then
            IFS="$DELIMITER" read -ra headers <<< "$line"
            for i in "${!headers[@]}"; do
                headers[$i]="$(trim "${headers[$i]}")"
            done
        fi
        continue
    fi

    if $USE_HEADER; then
        IFS="$DELIMITER" read -ra fields <<< "$line"

        if [ ${#fields[@]} -ne ${#headers[@]} ]; then
            echo "Ligne ignorée (nombre de colonnes incohérent) : $line"
            continue
        fi

        json_obj="{"
        for i in "${!headers[@]}"; do
            key="$(json_escape "${headers[$i]}")"
            value="$(trim "${fields[$i]}")"
            value="$(json_escape "$value")"
            json_obj+="\"$key\": \"$value\""
            if [ "$i" -lt $(( ${#headers[@]} - 1 )) ]; then
                json_obj+=", "
            fi
        done
        json_obj+="}"

        printf '%s\n' "$json_obj" >> "$OUTPUT_FILE"

        last_value="$(trim "${fields[-1]}")"
        labels_count["$last_value"]=$(( ${labels_count["$last_value"]:-0} + 1 ))

    else
        text="${line%"$DELIMITER"*}"
        label="${line##*"$DELIMITER"}"

        text="$(trim "$text")"
        label="$(trim "$label")"

        if [ "$text" = "$line" ]; then
            echo "Ligne ignorée (délimiteur non trouvé) : $line"
            continue
        fi

        text_escaped="$(json_escape "$text")"
        label_escaped="$(json_escape "$label")"

        printf '{"text": "%s", "label": "%s"}\n' "$text_escaped" "$label_escaped" >> "$OUTPUT_FILE"

        labels_count["$label"]=$(( ${labels_count["$label"]:-0} + 1 ))
    fi

    line_count=$((line_count + 1))

done < "$INPUT_FILE"

# --- Résumé ---
echo "Conversion terminée : $line_count lignes écrites dans '$OUTPUT_FILE'"
for label in "${!labels_count[@]}"; do
    echo "  - $label: ${labels_count[$label]}"
done