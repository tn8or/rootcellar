export RESTIC_PASSWORD=x RESTIC_REPOSITORY=/tmp/t/repo-$1
restic=/tmp/t/restic
echo "== $1: $(whoami)"
$restic init -q
for f in "$HOME/Library/Application Support/com.apple.TCC" "$HOME/Library/Safari" "$HOME/Library/Mail" "$HOME/Library/Messages" "$HOME/Documents"; do
  echo "-- $f"
  perl -e 'alarm 25; exec @ARGV' $restic backup "$f" 2>&1 | grep -v '^$' | head -8
done
echo finished
