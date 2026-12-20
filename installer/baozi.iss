; Baozi 安装器（Inno Setup 6）。
;
; 编译：tools/build-installer.ps1（CI 的 build.yml 也调它做校验）。
; 前提：dist/ 里有三个 exe（tools/build.ps1 产出），installer/ 里有图标。
;
; 两个安装选项（[Tasks] 里都默认勾选）：
;   taskindexservice  安装并立即启动索引服务 BaoziIndex —— 走 baozi-index.exe --install。
;                     索引服务是机器级服务，装它必须提权：安装器以
;                     PrivilegesRequired=admin 运行，--install 子进程继承管理员
;                     令牌，全程只弹这一次 UAC。
;   taskautostart     开机自启 —— 写 HKCU Run 键（值名 Baozi，命令带
;                     --mygo-opened-at-login），和程序内"开机启动"开关
;                     （mygo SetOpenAtLogin）同一条路、同一个值名、同一种命令格式，
;                     两边状态互通。不需要提权。
;
; 卸载：[UninstallRun] 先跑 `baozi.exe --uninstall`（停服务 + 删数据目录，
; 继承提权令牌不弹 UAC）；Run 值由 [Registry] 的 uninsdeletevalue 摘掉，
; [Code] 再清 StartupApproved 残留。
;
; 为什么自启用 [Registry] 而不是 [Run] + reg.exe：
;   reg.exe 的 /d 要写一个带引号的值，只能靠 \" 这样的转义绕；转义差一位就写进
;   一条带反斜杠的坏命令 —— 开机不启动，程序里又判定"没开自启"，两头都不对，
;   而且装完看不出来。[Registry] 由 Inno 自己做转义和写入，ValueData 里写
;   """{app}\baozi.exe"" --arg" 展开就是干净结果；顺带还能 uninsdeletevalue 自动
;   清理，用 Tasks: not taskautostart 在取消勾选时删掉上一次留下的值。

#define MyAppName "Baozi"
#define MyAppExeName "baozi.exe"
#define MyAppPublisher "l0rraine"
#define MyAppURL "https://github.com/l0rraine/baozi"
; 占位版本号：tools/build-installer.ps1 编译时替换成真实值（如 0.4.6）
#define MyAppVersion "0.0.0"

[Setup]
; AppId 只认十六进制字符（0-9A-F），GUID 格式但字符集要合法
AppId={{B0Z15E7A-4C8D-9F2E-A1B2-C3D4E5F60001}
AppName={#MyAppName}
AppVersion={#MyAppVersion}
AppVerName={#MyAppName} {#MyAppVersion}
AppPublisher={#MyAppPublisher}
AppPublisherURL={#MyAppURL}
AppSupportURL={#MyAppURL}
AppUpdatesURL={#MyAppURL}/releases
DefaultDirName={autopf}\{#MyAppName}
DefaultGroupName={#MyAppName}
DisableProgramGroupPage=yes
; 装服务必须提权：默认就是管理员安装，不允许降权（降权了索引服务装不上，
; 用户会莫名其妙少一个默认勾选的功能）
PrivilegesRequired=admin
OutputDir=..\dist
OutputBaseFilename=baozi-{#MyAppVersion}-setup
SetupIconFile=baozi-icon.ico
UninstallDisplayName={#MyAppName}
UninstallDisplayIcon={app}\{#MyAppExeName}
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
; 界面语言：跟随系统（中文版 Windows 自动用中文）
ShowLanguageDialog=no

[Languages]
Name: "en"; MessagesFile: "compiler:Default.isl"
; 简体中文语言文件随仓库入库（官方翻译，Zhenghan Yang 维护，需 Inno Setup 6.5+），
; 不依赖编译机上是否装过语言包，CI 也能编。
Name: "zh"; MessagesFile: "ChineseSimplified.isl"

[Tasks]
; 两个任务都默认勾选
Name: "taskindexservice"; Description: "安装索引服务（后台索引文件，搜索更快；需要一次管理员权限）"
Name: "taskautostart"; Description: "开机时自动启动 Baozi"

[Files]
Source: "..\dist\baozi.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\dist\baozi-hook.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\dist\baozi-index.exe"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{group}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"
Name: "{group}\卸载 {#MyAppName}"; Filename: "{uninstallexe}"
; 桌面快捷方式无条件创建（"开机自启"任务只管 Run 键，不该连带决定图标放不放）
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppExeName}"

[Registry]
; 开机自启：值名和命令必须与 mygo 的 SetOpenAtLogin 逐字一致（它比对的是整个
; 字符串），否则程序里会显示"未开启"，用户再点一次开关就会写出第二个值。
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; \
  ValueType: string; ValueName: "Baozi"; \
  ValueData: """{app}\{#MyAppExeName}"" --mygo-opened-at-login"; \
  Tasks: taskautostart; Flags: uninsdeletevalue

; 任务管理器里的"已禁用"状态单独记在 StartupApproved。只写 Run 值不够：
; 用户以前在那里关过自启的话，这条禁用记录会让新写的 Run 值依然不执行。
Root: HKCU; \
  Subkey: "Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run"; \
  ValueType: none; ValueName: "Baozi"; Tasks: taskautostart; Flags: deletevalue

; 反过来的情况：这次安装取消了「开机自启」，机器上却还留着上次写的值。
; 不清掉的话，"没勾却照样自启"比"勾了不自启"更让人困惑。
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; \
  ValueType: none; ValueName: "Baozi"; Tasks: not taskautostart; Flags: deletevalue
Root: HKCU; \
  Subkey: "Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run"; \
  ValueType: none; ValueName: "Baozi"; Tasks: not taskautostart; Flags: deletevalue

[Run]
; 顺序要紧：服务这条在前，启动主程序那条在后。
;
; 主程序一起来就会判定"索引服务装了没有/在不在跑"，而带 postinstall 的那条是
; 在「完成」页才执行的（[Run] 里的普通条目全部跑完才轮到那一页）。两条反过来的话，
; 面板先弹出来、服务还没装，用户第一眼看到的就是「未安装」，等几百毫秒才变——
; 装完即启动的场景里，这几百毫秒正好就是用户会去看设置的那几秒。
;
; 索引服务：提权装服务并立即启动。--install 对"服务已存在"是幂等的
; （更新 binPath 再 Start），所以升级覆盖安装也走这条。
; 不带 skipifsilent：静默安装时任务默认仍是勾选的，装出来的结果该和交互安装一致。
; 不带 --data-dir：--install 继承安装器的用户环境，自己算出的数据目录就是当前
; 用户的 %LOCALAPPDATA%\Baozi，和主程序一致；写死 {localappdata} 反而会在
; "标准用户输管理员密码提权"时把服务指到另一个账户的目录。
Filename: "{app}\baozi-index.exe"; \
  Parameters: "--install"; \
  StatusMsg: "正在安装索引服务…"; Tasks: taskindexservice; Flags: runhidden
; Windows 防火墙放行 Baozi（仅专用/域网络，公共网络不放）：
; 文件互传要监听随机 TCP 端口 + 固定 UDP 45917 做短码发现。没有这条规则时
; Windows 会在首次共享才弹一次询问，用户点了"取消"或没注意就永远被拦——
; 表现是接收方提示"局域网里没找到"，或者链接手机打不开。安装器本来就是管理员，
; 在这里一次把程序级规则写好（程序级规则覆盖它监听的任意端口，TCP/UDP 都算）。
; 先删后加，避免覆盖安装反复叠加同名规则。
Filename: "{sys}\netsh.exe"; \
  Parameters: "advfirewall firewall delete rule name=""Baozi 文件互传"""; \
  Flags: runhidden
Filename: "{sys}\netsh.exe"; \
  Parameters: "advfirewall firewall add rule name=""Baozi 文件互传"" dir=in action=allow program=""{app}\{#MyAppExeName}"" enable=yes profile=private,domain"; \
  StatusMsg: "正在放行 Windows 防火墙…"; Flags: runhidden
; 装完立即启动一次（不想启动取消勾选即可）
Filename: "{app}\{#MyAppExeName}"; Description: "启动 {#MyAppName}"; \
  Flags: nowait postinstall skipifsilent

[UninstallRun]
; 卸掉安装时加的防火墙放行规则（规则不存在时 netsh 返回非 0，忽略即可）。
Filename: "{sys}\netsh.exe"; \
  Parameters: "advfirewall firewall delete rule name=""Baozi 文件互传"""; \
  RunOnceId: "BaoziFirewallCleanup"; Flags: runhidden
; 停索引服务 + 删用户数据目录（%LOCALAPPDATA%\Baozi）。
; 安装器提权运行，子进程继承管理员令牌，这一步不会弹 UAC。
; RunOnceId 保证卸载重试时不重复执行。
Filename: "{app}\{#MyAppExeName}"; Parameters: "--uninstall"; \
  RunOnceId: "BaoziDataCleanup"

[Code]
// 索引服务以 SYSTEM 常驻，运行时锁着 baozi-index.exe。覆盖安装时若不先停下，
// [Files] 没法替换那个文件，只能把它排进"重启后替换"（版本目录里会留下
// baozi-index.exe.old），于是服务重启后跑的仍是旧版本 —— 现象就是
// "服务在跑、索引也在更新，但新逻辑一个都没生效"。
//
// 收尾再核对一遍：索引服务真的注册了、真的跑起来了没有；自启值写得对不对。
// 写失败（权限、被安全软件拦）时当场说一声，而不是等用户下次开机才发现。
//
// 服务的核对必须放在 ssDone：ssPostInstall 在 [Files] 装完就调用，而
// `baozi-index.exe --install` 是 [Run] 里的条目，[Run] 要等安装过程结束后
// 才执行（Inno 文档：after the program has been successfully installed,
// but before the Setup program displays the final dialog）。放在 ssPostInstall
// 里查，查的永远是上一版留下的服务——干净机器上必然误报"没装上"。
procedure CurStepChanged(CurStep: TSetupStep);
var
  ResultCode: Integer;
  RunValue, Want: String;
begin
  if CurStep = ssInstall then
  begin
    // 不管这次勾没勾服务都要停：文件总得替换，服务锁着就换不掉。
    // net stop 会等服务真的停下来才返回；服务没装过时返回非 0，忽略即可。
    Exec(ExpandConstant('{sys}\net.exe'), 'stop BaoziIndex /y', '',
      SW_HIDE, ewWaitUntilTerminated, ResultCode);
  end;

  if (CurStep = ssDone) and WizardIsTaskSelected('taskindexservice') then
  begin
    // --install 的输出被 runhidden 吞掉了，这里补一次"装上了没有"的核对：
    // 服务注册失败（安全软件拦、SCM 拒绝）时当场提示，而不是让用户以为
    // 搜索加速已经开了，实际一直在用主程序自己扫描。
    if (not Exec(ExpandConstant('{sys}\sc.exe'), 'query BaoziIndex', '',
        SW_HIDE, ewWaitUntilTerminated, ResultCode)) or (ResultCode <> 0) then
      MsgBox('索引服务没装上。搜索会退回到主程序自己扫描：功能还在，' +
        '只是每次开机要重扫一遍。', mbError, MB_OK)
    // 注册成功但没跑起来（启动失败、被杀软拦）：状态是 STOPPED 而不是 RUNNING。
    else if (not Exec(ExpandConstant('{sys}\cmd.exe'),
        '/c sc query BaoziIndex | find /i "RUNNING" >nul', '',
        SW_HIDE, ewWaitUntilTerminated, ResultCode)) or (ResultCode <> 0) then
      MsgBox('索引服务已经装上，但没有跑起来（可能被杀毒软件拦住了）。' + #13#10 +
        '搜索仍然可用：主程序会自己扫描，只是每次开机要重扫一遍。' + #13#10 +
        '可以稍后在 Baozi 设置 → 索引 → 启用快速索引 里重试。', mbInformation, MB_OK);
  end;

  if (CurStep = ssPostInstall) and WizardIsTaskSelected('taskautostart') then
  begin
    Want := '"' + ExpandConstant('{app}\{#MyAppExeName}') + '" --mygo-opened-at-login';
    if not RegQueryStringValue(HKCU,
      'Software\Microsoft\Windows\CurrentVersion\Run', 'Baozi', RunValue) then
      MsgBox('开机自启没写进注册表，Baozi 不会随登录启动。' + #13#10 +
        '可以在程序里的「开机启动」开关重试。', mbError, MB_OK)
    else if CompareText(RunValue, Want) <> 0 then
      MsgBox('开机自启的值和程序期望的不一致，可能不会生效：' + #13#10 +
        RunValue, mbInformation, MB_OK);
  end;
end;

// 卸载收尾：摘掉任务管理器"启动应用"里的残留状态（StartupApproved）。
// Run 值本身已由 [Registry] 的 uninsdeletevalue 删除。
// 用户数据目录已由上面的 --uninstall 删除。
procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  ResultCode: Integer;
begin
  if CurUninstallStep = usUninstall then
  begin
    // reg.exe delete 对"值不存在"返回非 0，属正常情况，忽略
    Exec(ExpandConstant('{sys}\reg.exe'),
      'delete "HKCU\Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run" /v Baozi /f',
      '', SW_HIDE, ewWaitUntilTerminated, ResultCode);
  end;
end;
