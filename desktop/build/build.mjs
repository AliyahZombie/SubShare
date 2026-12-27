// Run from the repository root after building the frontend. Production builds
// always embed the webview. No CLI executable is copied into any package.
import {execFileSync} from "node:child_process"
import {copyFileSync, mkdirSync, readFileSync, writeFileSync} from "node:fs"

const run = (exe,...args) => execFileSync(exe,args,{stdio:"inherit"})
const env = JSON.parse(execFileSync("go",["env","-json","GOOS","GOARCH"],{encoding:"utf8"}))
const {GOOS:os,GOARCH:arch}=env
const version=process.env.SUBSHARE_VERSION || "0.1.0-dev"
if (!/^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$/.test(version)) {
  throw new Error("Expected SUBSHARE_VERSION in semver format")
}
const numeric=version.split(/[-+]/)[0]
const out="dist/desktop"
const bundle=out+"/SubShare.app/Contents"
const win=os==="windows", mac=os==="darwin"
const binary=mac?bundle+"/MacOS/SubShare":out+(win?"/SubShare.exe":"/SubShare")
const ldflags="-s -w -X github.com/AliyahZombie/SubShare/internal/buildinfo.Version="+version+(win?" -H windowsgui":"")
mkdirSync(out,{recursive:true})

if(win){
  mkdirSync("dist/build",{recursive:true})
  const info=JSON.parse(readFileSync("desktop/build/windows/info.json","utf8"))
  info.fixed.file_version=info.fixed.product_version=numeric
  info.info["0409"].FileVersion=info.info["0409"].ProductVersion=version
  writeFileSync("dist/build/info.json",JSON.stringify(info))
  const manifest=readFileSync("desktop/build/windows/app.manifest","utf8").replace('version="0.1.0.0"',`version="${numeric}.0"`)
  writeFileSync("dist/build/app.manifest",manifest)
  run("wails3","generate","syso","-arch",arch,"-icon","desktop/icon.ico","-manifest","dist/build/app.manifest","-info","dist/build/info.json","-out",`cmd/subshare-desktop/wails_windows_${arch}.syso`)
}else if(mac){
  mkdirSync(bundle+"/Resources",{recursive:true})
  mkdirSync(bundle+"/MacOS",{recursive:true})
  copyFileSync("desktop/icon.icns",bundle+"/Resources/SubShare.icns")
  const plist=readFileSync("desktop/build/darwin/Info.plist","utf8")
  writeFileSync(bundle+"/Info.plist",plist.replaceAll("__VERSION__",numeric))
  process.env.MACOSX_DEPLOYMENT_TARGET="12.0"
}else if(os==="linux"){
  copyFileSync("desktop/icon.png",out+"/subshare.png")
}else{
  throw new Error("Unsupported desktop OS "+os)
}

run("go","build","-tags","production","-trimpath","-ldflags",ldflags,"-o",binary,"./cmd/subshare-desktop")
if(mac){
  run("codesign","--force","--deep","--sign","-",out+"/SubShare.app")
  run("codesign","--verify","--deep","--strict",out+"/SubShare.app")
}
if(process.argv.includes("--package")){
  const prefix=`dist/packages/subshare-client-${mac?"macos":os}-${arch}`
  mkdirSync("dist/packages",{recursive:true})
  if(mac)run("ditto","-c","-k","--sequesterRsrc","--keepParent",out+"/SubShare.app",prefix+".zip")
  else if(win)run("tar","-a","-cf",prefix+".zip","-C",out,"SubShare.exe")
  else run("tar","-czf",prefix+".tar.gz","-C",out,"SubShare","subshare.png")
}
