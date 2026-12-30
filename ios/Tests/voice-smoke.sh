#!/bin/bash
# macOS Apple Silicon, Xcode 26+. Uses synthetic speech only.
# Downloads and reuses the same 652 MB model as the app, in a separate test cache.
set -euo pipefail
cd "$(dirname "$0")/.."
cache="${MEMTWIG_TEST_CACHE:-$HOME/Library/Caches/MemtwigSpeechQA}"
voice=Memtwig/Features/Voice
mkdir -p "$cache/smoke/Sources/Smoke"
cp "$voice"/{LiveTranscript,FluidSpeechSession,FluidSpeechPack}.swift "$cache/smoke/Sources/Smoke/"
revision=$(awk '/^    revision: / {print $2; exit}' project.yml)
test -n "$revision"
cd "$cache"
cat >smoke/Package.swift <<EOF
// swift-tools-version: 6.0
import PackageDescription
let package = Package(name: "Smoke", platforms: [.macOS(.v15)],
    dependencies: [.package(url: "https://github.com/altic-dev/FluidAudio", revision: "$revision")],
    targets: [.executableTarget(name: "Smoke", dependencies: [.product(name: "FluidAudio", package: "FluidAudio")])])
EOF
say -v Alice -o it.aiff 'Ricordami di inviare il documento domani mattina alle nove.'
say -v Samantha -o en.aiff 'The next meeting is on Friday morning at nine.'
say -v Alice -o lunga.aiff 'Domani mattina alle nove abbiamo una riunione importante con il cliente. Ricordati di preparare i dati delle vendite, di controllare il calendario e di chiamare Marco prima di uscire. Quando hai finito mandami un messaggio e poi ci vediamo in ufficio per parlare del progetto.'
cat >smoke/Sources/Smoke/main.swift <<'SWIFT'
import Foundation
import FluidAudio
@preconcurrency import AVFoundation
let dir=URL(fileURLWithPath:"../testinstall")
try await FluidSpeechPack.prepare(at:dir) { _ in }
let models = try await AsrModels.load(from:dir,version:.fluidParakeetPro)
for lang in ["it","en","lunga"] {
 let file = try AVAudioFile(forReading: URL(fileURLWithPath:"../"+lang+".aiff"))
 let m = FluidSpeechSession()
 try await m.start(models:models)
 while file.framePosition < file.length {
  let buf = AVAudioPCMBuffer(pcmFormat:file.processingFormat,frameCapacity:2048)!
  try file.read(into:buf)
  await m.streamAudio(buf)
 }
 let result = try await m.finish()
 print(lang, result)
 let keywords = ["it": ["documento","domani","mattina"], "en": ["meeting","friday","morning"],
                 "lunga": ["riunione","calendario","marco","progetto"]]
 precondition(keywords[lang]!.allSatisfy { result.lowercased().contains($0) }, "Missing words in " + lang)
 await m.cancel()
}
let silent = FluidSpeechSession()
try await silent.start(models:models)
let fmt = AVAudioFormat(standardFormatWithSampleRate:16000,channels:1)!
for _ in 0..<8 {
 let buf = AVAudioPCMBuffer(pcmFormat:fmt,frameCapacity:16000)!
 buf.frameLength = 16000
 buf.floatChannelData![0].update(repeating:0,count:16000)
 await silent.streamAudio(buf)
}
let silence = try await silent.finish()
precondition(silence.isEmpty)
await silent.cancel()
print("silence OK")
SWIFT
cd smoke
swift run Smoke
