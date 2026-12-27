param($Sdk=$env:ANDROID_HOME,$Platform="$Sdk/platforms/android-37.2",$Jdk=$env:JAVA_HOME,[switch]$Watch)
$ErrorActionPreference='Stop'
Set-Location $PSScriptRoot
$env:JAVA_HOME=$Jdk
$env:Path="$Jdk/bin;$env:Path"
$bt="$Sdk/build-tools/37.0.0"
$android="$Platform/android.jar"
function Invoke-BuildStep($Tool) { & $Tool @args; if($LASTEXITCODE){throw "$Tool failed"} }
New-Item -ItemType Directory -Force build/classes,build/dex | Out-Null
Invoke-BuildStep "$bt/aapt2.exe" compile --dir res -o build/res.zip
Invoke-BuildStep "$bt/aapt2.exe" link -I $android --manifest AndroidManifest.xml -A assets -o build/app.apk build/res.zip
Invoke-BuildStep javac -encoding UTF-8 --release 8 -classpath "$android;libs/*" -d build/classes (Get-ChildItem src/*.java).FullName
Invoke-BuildStep jar cf build/app.jar -C build/classes .
Invoke-BuildStep "$bt/d8.bat" --release --lib $android --min-api 26 --output build/dex build/app.jar libs/classes.jar libs/wrapper.jar
Invoke-BuildStep jar uf build/app.apk -C build/dex classes.dex -C native lib/armeabi-v7a -C native lib/arm64-v8a
if(!$Watch){Invoke-BuildStep jar uf build/app.apk -C native lib/x86_64}
Invoke-BuildStep "$bt/zipalign.exe" -f -P 16 4 build/app.apk build/aligned.apk
if(!(Test-Path build/local.jks)){
 Invoke-BuildStep keytool -genkeypair -keystore build/local.jks -storepass android -keypass android -alias local -dname CN=Local -keyalg RSA -keysize 2048 -validity 10000
}
Invoke-BuildStep "$bt/apksigner.bat" sign --ks build/local.jks --ks-pass pass:android --out build/Orbit.apk build/aligned.apk
Invoke-BuildStep "$bt/apksigner.bat" verify build/Orbit.apk
