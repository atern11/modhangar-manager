#!/bin/sh
# Writes frontend/licences.txt: the licences of everything by other people that goes inside the program.
# Run it after changing go.mod. The fonts and icons come from the packages of the website: sh scripts/licences.sh <its node_modules>
set -e
cd "$(dirname "$0")/.."
W=${1:?path to the node_modules of the website}
one() { printf '\n%s\n%s\n\n' "$1" '------------------------------------------------------------'; tr -d '\r\f' < "$2"; }
{
  echo 'Modhangar Manager includes these pieces by other people, each under its own licence.'
  one 'Archivo (font)' "$W/@fontsource-variable/archivo/LICENSE"
  one 'Red Hat Text (font)' "$W/@fontsource-variable/red-hat-text/LICENSE"
  one 'Lucide (icons)' "$W/lucide-static/LICENSE"
  one 'Go' "$(go env GOROOT)/LICENSE"
  GOOS=windows go list -tags desktop,production -deps -f '{{with .Module}}{{if .Dir}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}' . | sort -u | while IFS='|' read -r m v d; do
    [ -n "$v" ] || continue
    for f in "$d"/LICENSE*; do one "https://$m $v" "$f"; done
  done
} > frontend/licences.txt
