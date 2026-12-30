$env:RESTIC_PASSWORD = 'x'; $env:RESTIC_REPOSITORY = 'C:\t\repo'; $env:RESTIC_CACHE_DIR = 'C:\t\cache'
$restic = 'C:\t\restic.exe'; $src = 'C:\Users\runneradmin\trial'; $hive = 'C:\Users\runneradmin\NTUSER.DAT'
"== who: $(whoami), home: $env:USERPROFILE"
& $restic init
"== without VSS"; & $restic backup $src $hive; "exit code $LASTEXITCODE"
"== with VSS"; $t = Get-Date; & $restic backup --use-fs-snapshot $src $hive; "exit code $LASTEXITCODE, $(((Get-Date) - $t).TotalSeconds) s"
"== in the backup"; & $restic ls latest
"== the open file"; & $restic dump latest /C/Users/runneradmin/trial/open.txt
"== the private file"; & $restic dump latest /C/Users/runneradmin/trial/private.txt
"== shadows left"; vssadmin list shadows
"== the data folder that the user made"; & C:\t\rootcellar.exe status --data-dir C:\t\data; "exit code $LASTEXITCODE"
"== our SSH client as this account"; $env:RESTIC_BIN = $restic; Set-Location C:\t\src\internal\sftplink; & C:\t\sftplink.test.exe '-test.v' 2>&1 | Select-String -Pattern '^(---|===|PASS|FAIL|ok|\s+\S+\.go)' | Select-String -NotMatch 'RUN'; "exit code $LASTEXITCODE"
