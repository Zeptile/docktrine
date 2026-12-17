# Docktrine CLI installer for Windows
#
# Installs the docktrine command from your Docktrine server, the same
# version as the server. In PowerShell:
#
#   irm https://docktrine.example.com/cli.ps1 | iex
#
# It goes in %LOCALAPPDATA%\Programs\docktrine, which it adds to your PATH,
# and offers to log in to the server. cli.sh does the same from Git Bash.
# To choose the directory:
#
#   $env:DOCKTRINE_INSTALL_DIR = "C:\tools"; irm https://docktrine.example.com/cli.ps1 | iex
#
# $env:DOCKTRINE_NO_MODIFY_PATH = 1 leaves your PATH alone, and
# $env:DOCKTRINE_NO_LOGIN = 1 doesn't offer to log in.
#
# Run it again any time to reinstall; `docktrine update` does the same.
#
# It runs inside your PowerShell session, so it never calls exit (that would
# close the window): on an error it says what went wrong and stops. All of
# it is one script block, so a download cut short never runs half a script.

& {
	# Filled in when Docktrine serves this script
	$DocktrineUrl = ""

	$ErrorActionPreference = "Stop"
	# Windows PowerShell's progress bar makes downloads many times slower
	$ProgressPreference = "SilentlyContinue"
	# Windows PowerShell 5.1 may not offer TLS 1.2 by default
	try {
		[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
	} catch {}

	function Step($msg) { Write-Host "> " -ForegroundColor Cyan -NoNewline; Write-Host $msg }
	function Ok($msg) { Write-Host "OK " -ForegroundColor Green -NoNewline; Write-Host $msg }
	function Warn($msg) { Write-Host "! " -ForegroundColor Yellow -NoNewline; Write-Host $msg }
	function Info($msg) { Write-Host "  $msg" -ForegroundColor DarkGray }
	function Fail($msg, [string[]]$more) {
		Write-Host ""
		Write-Host "x $msg" -ForegroundColor Red
		foreach ($line in $more) { Write-Host "  $line" }
		Write-Host ""
	}

	# ------------------------------------------------------------ checks

	if (-not $DocktrineUrl) { $DocktrineUrl = $env:DOCKTRINE_URL }
	if (-not $DocktrineUrl) { $DocktrineUrl = $env:DOCKTRINE_API_URL }
	if (-not $DocktrineUrl) {
		Fail "This script doesn't know where your Docktrine server is." @(
			"Set the address first, e.g.:",
			'  $env:DOCKTRINE_API_URL = "https://docktrine.example.com"; irm $env:DOCKTRINE_API_URL/cli.ps1 | iex')
		return
	}
	$DocktrineUrl = $DocktrineUrl.TrimEnd("/")

	# The machine's processor, not this process's: an x64 PowerShell on an
	# ARM64 machine still gets the native build
	$arch = $null
	try {
		$arch = [string][System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture
	} catch {}
	# Which an emulated Windows PowerShell may report as X64
	if ("$env:PROCESSOR_ARCHITEW6432 $env:PROCESSOR_IDENTIFIER" -match "ARM64|ARMv[89]") { $arch = "ARM64" }
	if (-not $arch) {
		$arch = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
	}
	switch -regex ($arch) {
		"^(X64|AMD64)$" { $arch = "amd64" }
		"^ARM64$" { $arch = "arm64" }
		default {
			Fail "There's no Docktrine CLI for $arch processors." @("There are builds for x86-64 (amd64) and ARM64.")
			return
		}
	}

	# ------------------------------------------------------------ download

	$name = "docktrine-windows-$arch.exe"
	$tmpDir = Join-Path ([IO.Path]::GetTempPath()) ("docktrine-" + [Guid]::NewGuid().ToString("N"))
	New-Item -ItemType Directory -Path $tmpDir -Force | Out-Null
	try {
		$tmp = Join-Path $tmpDir "docktrine.exe"
		Step "Downloading the CLI for windows/$arch from $DocktrineUrl"
		try {
			Invoke-WebRequest -UseBasicParsing -UserAgent "docktrine-cli-installer" -Uri "$DocktrineUrl/cli/$name" -OutFile $tmp
		} catch {
			Fail "Couldn't download $DocktrineUrl/cli/$name" @(
				"$($_.Exception.Message)",
				"Check that the address is right and that this machine can reach it.")
			return
		}

		try {
			$sums = (Invoke-WebRequest -UseBasicParsing -UserAgent "docktrine-cli-installer" -Uri "$DocktrineUrl/cli/checksums.txt").Content
			if ($sums -is [byte[]]) { $sums = [Text.Encoding]::UTF8.GetString($sums) }
		} catch {
			Fail "Couldn't download the checksums from $DocktrineUrl/cli/checksums.txt" @("$($_.Exception.Message)")
			return
		}
		$want = $null
		foreach ($line in ($sums -split "`r?`n")) {
			$fields = $line -split "\s+"
			if ($fields.Count -ge 2 -and $fields[1] -eq $name) { $want = $fields[0] }
		}
		$got = (Get-FileHash -Algorithm SHA256 -Path $tmp).Hash
		if (-not $want -or $want -ne $got) {
			# -ne on strings ignores case, as hex should
			Fail "The download is damaged: its checksum doesn't match the server's." @(
				"Run the command again. If it keeps happening, something between",
				"here and $DocktrineUrl is changing the file.")
			return
		}
		Ok "Checksum verified"

		# Windows PowerShell 5.1 turns a native program's stderr into errors,
		# which "Stop" would throw: relax it for this one call
		$ErrorActionPreference = "Continue"
		try {
			$version = (& $tmp --version 2>$null | Out-String).Trim()
		} catch {
			$version = ""
		}
		$ErrorActionPreference = "Stop"
		if ($LASTEXITCODE -ne 0 -or -not $version) {
			Fail "The downloaded CLI doesn't run on this machine (windows/$arch)."
			return
		}
		# "docktrine version v0.4.0" -> "v0.4.0"
		$version = ($version -split " version ")[-1]

		# -------------------------------------------------------- install

		$dir = $env:DOCKTRINE_INSTALL_DIR
		if (-not $dir) { $dir = Join-Path $env:LOCALAPPDATA "Programs\docktrine" }
		Step "Installing to $dir"
		$dest = Join-Path $dir "docktrine.exe"
		$old = "$dest.old"
		try {
			New-Item -ItemType Directory -Path $dir -Force | Out-Null
			Copy-Item $tmp "$dest.new" -Force
			# Windows won't replace a running .exe, but will rename it: move
			# the old one aside, then the new one in
			if (Test-Path $old) { Remove-Item $old -Force -ErrorAction SilentlyContinue }
			# Still running since an earlier update
			if (Test-Path $old) { $old = "$old-$PID" }
			if (Test-Path $dest) { Move-Item $dest $old -Force }
			Move-Item "$dest.new" $dest -Force
		} catch {
			Fail "Couldn't install to $dir." @(
				"$($_.Exception.Message)",
				"Install somewhere you can write instead:",
				'  $env:DOCKTRINE_INSTALL_DIR = "$HOME\bin"; irm ' + "$DocktrineUrl/cli.ps1 | iex")
			return
		}
		# Gone unless a docktrine was running; the CLI cleans it up later
		if (Test-Path $old) { Remove-Item $old -Force -ErrorAction SilentlyContinue }
		Ok "Installed docktrine $version to $dest"

		# ---------------------------------------------------------- PATH

		# Read unexpanded, so entries like %USERPROFILE%\bin stay as they are.
		# cli.sh does the same from Git Bash
		$dir = $dir.TrimEnd("\")
		$key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey("Environment", $true)
		$userPath = [string]$key.GetValue("Path", "", "DoNotExpandEnvironmentNames")
		$entries = @($userPath -split ";" | Where-Object { $_ })
		$have = @($entries | ForEach-Object { [Environment]::ExpandEnvironmentVariables($_).TrimEnd("\") })
		if ($have -notcontains $dir) {
			if ($env:DOCKTRINE_NO_MODIFY_PATH) {
				Warn "$dir isn't on your PATH. Add it under ""Edit environment variables for your account""."
			} else {
				$key.SetValue("Path", (($entries + $dir) -join ";"), "ExpandString")
				# Tells Explorer, so new windows get it
				[Environment]::SetEnvironmentVariable("DOCKTRINE_PATH_DIR", $null, "User")
				Ok "Added $dir to your PATH"
			}
		}
		$key.Close()
		if (($env:Path -split ";") -notcontains $dir) { $env:Path = "$env:Path;$dir" }
		$found = Get-Command docktrine -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
		if ($found -and $found.Source -ne $dest) {
			Write-Host ""
			Warn "Another docktrine comes first on your PATH: $($found.Source)"
			Info "Remove it, or run $dest."
		}

		Write-Host ""
		Write-Host "OK The Docktrine CLI is ready." -ForegroundColor Green
		Write-Host ""
		# With only a login saved for this server: a key in the environment
		# may be for another one
		$envUrl, $envKey = $env:DOCKTRINE_API_URL, $env:DOCKTRINE_API_KEY
		$loggedIn = $false
		$ErrorActionPreference = "Continue"
		try {
			$env:DOCKTRINE_API_URL = $env:DOCKTRINE_API_KEY = $null
			& $dest whoami --api-url $DocktrineUrl *> $null
			if ($LASTEXITCODE -eq 0) {
				Ok "You're logged in to $DocktrineUrl"
				$loggedIn = $true
			} elseif (-not $envKey -and -not $env:DOCKTRINE_NO_LOGIN) {
				# Only when there's someone to ask; Read-Host throws under
				# -NonInteractive
				$ask = $false
				try { $ask = [Environment]::UserInteractive -and -not [Console]::IsInputRedirected -and -not [Console]::IsOutputRedirected } catch {}
				$answer = "n"
				if ($ask) {
					try { $answer = Read-Host "Log in to $DocktrineUrl now? [Y/n]" } catch {}
				}
				if ($answer -match "^\s*(y|yes)?\s*$") {
					& $dest login $DocktrineUrl
					$loggedIn = $LASTEXITCODE -eq 0
				}
			}
		} catch {
		} finally {
			$env:DOCKTRINE_API_URL, $env:DOCKTRINE_API_KEY = $envUrl, $envKey
			$ErrorActionPreference = "Stop"
		}
		if (-not $loggedIn) {
			Write-Host "Log in to this server, with an API key from $DocktrineUrl/#/account:"
			Write-Host ""
			Write-Host "  docktrine login $DocktrineUrl"
		}
		Write-Host ""
		Info "Later, ``docktrine update`` brings it up to date with the server."
		Write-Host ""
	} finally {
		Remove-Item $tmpDir -Recurse -Force -ErrorAction SilentlyContinue
	}
}
