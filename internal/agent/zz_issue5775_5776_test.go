package agent

import ()

// #5775/#5776: byte-slice truncation produced invalid UTF-8 on CJK-mixed
// strings. All truncation/excerpt paths must emit valid UTF-8.

const cjkMixed = "重构 userLoginHandler 模块的鉴权逻辑并补充相应的错误处理 including retry"
