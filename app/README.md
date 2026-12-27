# TinyBoard for Wear OS

适配 Galaxy Watch6 44 mm 圆屏的独立只读客户端。包名 date.nmsl.orbit。申请 INTERNET、ACCESS_NETWORK_STATE 和 RECEIVE_BOOT_COMPLETED，第三项用于让系统在重启后保留已开启的调度。首页读 https://board.nmsl.date/api/messages?order=desc&limit=12 ，点刷新更新，刷新中禁止重复请求。成功和失败提示均显示 2.5 秒。失败保留上次成功时间和原列表，可重试。服务端没有 before 参数，点更早留言会扩大查询窗口，最多显示最近 100 条。只在本地应用缓存目录保存最近 12 条，系统可清理。两个刷新按钮并排等宽，均高 44 dp，间距 8 dp。左侧手动刷新，右侧切换自动刷新，显示“自动 · 30秒”表示开启，“自动 · 关”表示关闭。自动刷新默认关闭，选择保存在本机。开启后，列表在前台亮屏且有焦点时每 30 秒尝试刷新一次，阅读详情时暂停。后台由 JobScheduler 按 15 分钟周期申请联网更新缓存，系统可能延迟或跳过。没有常驻服务和唤醒锁，关闭开关时取消任务。顶部显示手表系统时间，首页另列上次成功更新时间。

点卡片阅读，竖滑或用系统传入的旋转事件滚动，详情内长公式、代码和表格自动换行。窄表保留列布局，宽表逐行显示字段和值。无法拆开的超宽公式回退到可换行源码。从左边缘右滑或按返回键回到列表。底部可查看原文。列表使用纯文本摘要。详情使用 Marked 18.4.4 和 KaTeX 0.19.2，QuickJS Wrapper 3.2.3 在工作线程临时加载，排版完成后关闭。正文按字符串属性传入，忽略 HTML，不加载外部图片，不打开链接。公式使用 KaTeX 生成的 MathML 树和原生 Canvas 排版，适合常用上下标、积分、分式、根号和矩阵。复杂宏、特殊字体、颜色、伸缩括号等不保证与浏览器一致。单条超过 350 个区块会退回原文，单个超过 1800 字符或解析失败的公式显示源码。升级 KaTeX 后须复测内部树格式。

## 安装

手表开启开发者选项和无线调试，电脑与手表在同一网络。使用配对页的端口进行配对，随后使用无线调试主页的连接端口。按手表实际地址替换下面的示例占位符。

~~~powershell
adb pair 手表IP:配对端口
adb connect 手表IP:连接端口
adb -s 手表IP:连接端口 install -r TinyBoard-Watch6.apk
~~~

安装后可关闭无线调试。此 APK 为本地测试签名，签名私钥未包含在源码包内。自行重新构建的 APK 将使用不同签名，首次替换需先卸载旧版，缓存会清空。

## 构建

PowerShell 7，JDK 21，Android SDK Build Tools 37.0.0，Android SDK Platform 37.2。配置 JAVA_HOME、ANDROID_HOME 后在解压目录执行以下命令。依赖已随源码提供，无需 Gradle。可用 -Platform 单独指定含 android.jar 的平台目录。

~~~powershell
./build.ps1 -Watch
node test.cjs
~~~

build/Orbit.apk 为签名产物。省略 -Watch 可加入 x86_64，供模拟器使用。Node 22+ 仅用于测试。build/local.jks 为本地测试密钥，请勿用于商店发布。第三方授权文件在 assets/licenses 下，QuickJS Wrapper 使用 Apache 2.0。原始组件来自 npm 的 marked、katex 和 Maven Central 的 wang.harlon.quickjs 的 wrapper-android、wrapper-java。

## 验证范围

Wear OS API 37.2 x86_64 模拟器，480 × 480 圆屏，340 dpi。通过真实站点检查了列表和详情、横滑、返回、再次打开。列表 TOTAL PSS 24576 KiB，带积分的详情页 30388 KiB，静置 top 单次采样为 0.0%。这不是峰值或续航测量。未实测三星 ARM 真机、触控表圈事件或不同系统字体设置。







