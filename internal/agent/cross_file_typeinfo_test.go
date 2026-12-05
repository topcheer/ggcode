package agent

import ()

const impact2164Old = "package p\n\ntype Server struct{}\n\nfunc (s *Server) run() {}\n"
const impact2164New = "package p\n\ntype Server struct{}\n"
