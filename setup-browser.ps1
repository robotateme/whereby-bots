$ErrorActionPreference = 'Stop'
$zip = Join-Path $env:TEMP ("chrome-" + [guid]::NewGuid() + ".zip")
try {
    Invoke-WebRequest -UseBasicParsing -Uri 'https://storage.googleapis.com/chrome-for-testing-public/159.0.8154.112/win64/chrome-win64.zip' -OutFile $zip
    if ((Get-FileHash -Algorithm SHA256 $zip).Hash -ne '15213afbf51b58d415731ad42d53fac7e2151b534c4325c2b14c5899e9ca9f31') { throw 'Chrome checksum mismatch' }
    Expand-Archive -Path $zip -DestinationPath (Join-Path $PSScriptRoot 'browser') -Force
} finally {
    Remove-Item -LiteralPath $zip -ErrorAction SilentlyContinue
}
