#!/bin/sh
# Bergfried: Chromium does not notice most clipboard changes made by x11vnc (the paste from the Mac).
# So take x11vnc's text over with xclip, which it does notice. Anything copied inside the browser stays
# untouched: x11vnc is recognised by its TARGETS answer, which is not a readable list of names.
umask 077
f="$(mktemp)"
trap 'rm -f "$f"' EXIT
while sleep 0.2; do
    t="$(timeout 2 xclip -o -selection clipboard -t TARGETS 2>/dev/null | tr -d '\0')"
    [ -n "$t" ] || continue
    case "$t" in *TARGETS*) continue ;; esac
    timeout 2 xclip -o -selection clipboard -t STRING >"$f" 2>/dev/null &&
        xclip -i -selection clipboard -t UTF8_STRING <"$f" >/dev/null 2>&1
    : >"$f"
done
