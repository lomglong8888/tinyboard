(function () {
  "use strict";
  if (typeof katex === "undefined") {
    return;
  }
  var nodes = document.querySelectorAll(".math-inline[data-tex], .math-display[data-tex]");
  for (var i = 0; i < nodes.length; i++) {
    var el = nodes[i];
    var tex = el.getAttribute("data-tex");
    if (!tex) {
      continue;
    }
    try {
      katex.render(tex, el, {
        displayMode: el.classList.contains("math-display"),
        throwOnError: false,
        strict: "ignore",
        trust: false
      });
    } catch (err) {
      // 保留服务端输出的 TeX 原文作为降级显示。
    }
  }
})();
