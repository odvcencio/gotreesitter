; inherits: c
; Source: nvim-treesitter/nvim-treesitter runtime/queries/glsl/highlights.scm at a2f694478be07f89c2d03cc17858a8745a400c4b (Apache-2.0)
; Change: none.

[
  "in"
  "out"
  "inout"
  "uniform"
  "shared"
  "layout"
  "attribute"
  "varying"
  "buffer"
  "coherent"
  "readonly"
  "writeonly"
  "precision"
  "highp"
  "mediump"
  "lowp"
  "centroid"
  "sample"
  "patch"
  "smooth"
  "flat"
  "noperspective"
  "invariant"
  "precise"
] @keyword.modifier

"subroutine" @keyword.function

(extension_storage_class) @keyword.modifier

((identifier) @variable.builtin
  (#lua-match? @variable.builtin "^gl_"))
