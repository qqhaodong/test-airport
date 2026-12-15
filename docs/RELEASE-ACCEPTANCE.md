# Developer-0.1 正式发布收证清单

本清单用于正式 macOS 发布候选。仓库中的 `pnpm qa:package` 生成未签名的本地 QA `.app`。`pnpm qa:integration` 检查打包结构和失败清理。QA 清单 `qa-manifest.json` 的 `schemaVersion: 2` 记录全部前端产物、关键应用文件和选定运行时文件的哈希，以及 sidecar 实际 Go 构建信息、所用工具链和打包时源码指纹。源码指纹覆盖 Git 中已跟踪及标准未跟踪的应用构建输入，排除本地数据、凭证、密钥和报告。正式发行产物须在签名机独立记录完整哈希。

## 平台范围和最低系统版本

当前 README 将 macOS 作为产品平台，将 Windows x64 列为开发预览。历史决策曾要求 macOS 12+，但锁定的 Electron 45.2.2 主程序、Framework 和 helpers 当前的 `LC_BUILD_VERSION` 最低版本为 macOS 13.0；新生成的 arm64 QA `Info.plist` 会拒绝声明低于 Electron 实际要求的系统版本。macOS x64 QA 包引用本机 Electron 的部署下限，清单明确这是参考值，x64 运行时仍须在对应平台验证。正式发布前须由产品负责人确认 macOS 12 承诺是否仍有效。若仍有效，需更换为支持 macOS 12 的受支持 Electron，并对整个运行时依赖树实测后再生成包。

Windows 仍为开发预览。macOS QA `.app`、Go Windows 交叉编译及 Windows 代码静态检查均不能代替 Windows 安装器、签名和实机验证。Linux 当前不在支持范围。

## 本地候选 QA

1. 在唯一主仓库最终候选上记录 `git rev-parse HEAD`、`git rev-parse HEAD^{tree}`、完整 `git status --porcelain=v1` 和 `git diff HEAD`，包括新增文件的内容哈希。
2. 运行 `pnpm lint`、`pnpm typecheck`、`pnpm test`、`pnpm build`、`pnpm qa:integration`、`pnpm smoke` 与 `pnpm budget:frontend`。
3. 运行 `IPCHECK_TARGET=darwin-x64 pnpm build:engine` 后再执行 `pnpm qa:package --arch both`。该命令在 arm64 宿主真实启动 arm64 QA 包；x64 QA 路径在没有 x64 Electron 时只验证结构和 launcher，并必须在证据里保留此限制。
4. 保存 QA manifest、QA 日志、smoke 摘要、前端预算结果及产物 SHA-256。所有实际运行的数据目录应是独立的临时目录。
5. 在刚生成的 arm64 QA 包上运行 `node scripts/evidence/capture-native-window-matrix.mjs --phase=all --packaged-qa`。保留正常退出和弹窗焦点回归的 JSON 结果。用 `node scripts/evidence/capture-launch-performance.mjs --label candidate --require-route-chunks` 采集本机启动和路由分块结果，保留观察器安装时机和清理状态。

## 发行签名机

发行包必须从经过代码审查的冻结源码树生成。不要拿通用 QA bundle 直接改名发版，也不要在 QA 脚本里写入或读取私钥。

1. 在无本地改动的、经批准的源树中记录提交、tree hash、pnpm/Node/Go 版本、锁文件与构建器版本，并复算 `qa-manifest.json` 的源码指纹。候选若来自已批准的未提交源码，应先生成包含新增文件的受控、只读源码归档及 SHA-256，再在签名机校验该归档；不可只传 HEAD hash。
2. 分别按 macOS arm64 和 x64 构建：macOS runner 下载/安装匹配架构的 Electron 45.2.2；在 x64 runner 构建或交叉编译 x64 sidecar；两架构都将 `darwin-{arch}` mihomo v1.19.14 锁定归档 stage 到 `Contents/Resources/clash-kernel`，复核 archive 与 binary digest。核对 Electron、所有 Framework/helper、应用和 sidecar 的最低系统版本都符合已批准支持矩阵。
3. 生成正式产品标识与版本元数据，显式构建 DMG/安装包，并用 Developer ID Application、Hardened Runtime、时间戳及项目所需的最小 entitlements 逐个签署嵌套 Framework/helper、sidecar 与 `.app`。`codesign --deep --strict` 用于验证完整性，不能代替正确的嵌套签名流程。保存不含密钥的签名身份、Team ID、签名产物哈希及签名日志。
4. 提交最终 DMG（如分发 `.pkg`，另用 Developer ID Installer）给 Apple 公证服务，记录 submission ID 和 Accepted 状态。Accepted 后 stapling，验证 `stapler validate`、`hdiutil verify`、`codesign --verify --deep --strict`、`spctl --assess`。
5. 在清洁的 arm64 Mac 和 Intel Mac（Intel 如仍在支持范围），默认 Gatekeeper 设置、标准用户、全新用户数据目录下安装并启动；记录 macOS 版本、架构、产物哈希、窗口可用、sidecar health、正常退出与无残留进程。对既有用户态再做升级，保留数据库并可回退；在隔离的可丢弃数据目录测试回退路径。
6. 签名机收证结束后，通过受控发布渠道交付 DMG/PKG、哈希、签名/公证验证日志和支持矩阵。正式发布按钮仅在独立审核确认每个平台/架构的证据齐全后使用。

### 签名机最终检查命令

将 `APP` 指向发行镜像挂载后的应用，将 `DMG` 指向最终发行文件。保存应用的签名验证输出与发行文件的 SHA-256。

```sh
codesign --verify --deep --strict --verbose=2 "$APP"
codesign -dv --verbose=4 "$APP" 2>&1
xcrun stapler validate "$DMG"
hdiutil verify "$DMG"
spctl --assess --type open --context context:primary-signature "$DMG"
spctl --assess --type execute "$APP"
shasum -a 256 "$DMG"
```

测试通过与签名、公证、目标机实测是不同的证据。任一缺失时，候选只可标为内部 QA，不得标成正式上线通过。
