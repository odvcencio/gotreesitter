//go:build cgo && treesitter_c_parity

package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	cgoharness "github.com/odvcencio/gotreesitter/cgo_harness"
	"github.com/odvcencio/gotreesitter/cgo_harness/internal/parsegap"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
	"github.com/odvcencio/gotreesitter/internal/diag"
	"github.com/odvcencio/gotreesitter/internal/luapattern"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

const resultSchema = "parse-gap-v1"

type corpusManifest struct {
	Schema string          `json:"schema"`
	Sets   []corpusSetSpec `json:"sets"`
}

type corpusSetSpec struct {
	Name         string   `json:"name"`
	Language     string   `json:"language"`
	Root         string   `json:"root,omitempty"`
	Roots        []string `json:"roots,omitempty"`
	Files        []string `json:"files,omitempty"`
	Include      []string `json:"include,omitempty"`
	Order        string   `json:"order,omitempty"`
	MaxFiles     int      `json:"max_files,omitempty"`
	MaxFileBytes int64    `json:"max_file_bytes,omitempty"`
}

type queryManifest struct {
	Schema  string      `json:"schema"`
	Queries []querySpec `json:"queries"`
}

type querySpec struct {
	Language string `json:"language"`
	Name     string `json:"name"`
	Query    string `json:"query"`
}

type editManifest struct {
	Schema   string     `json:"schema"`
	Fixtures []editSpec `json:"fixtures"`
}

type editSpec struct {
	Language string            `json:"language"`
	Name     string            `json:"name"`
	Selector string            `json:"selector"`
	Edit     map[string]string `json:"edit"`
}

type sample struct {
	Set      string
	Language string
	Path     string
	RelPath  string
	Bytes    int
	Source   []byte
	SHA256   string
}

type runner struct {
	name          string
	entry         grammars.LangEntry
	support       grammars.ParseSupport
	goLang        *gotreesitter.Language
	goParser      *gotreesitter.Parser
	cLang         *sitter.Language
	c             *sitter.Parser
	profile       *diag.AmbiguityProfile
	hotShapeLimit int
	phaseTiming   bool
}

type reportRow struct {
	Schema              string        `json:"schema"`
	Repo                string        `json:"repo,omitempty"`
	Commit              string        `json:"commit,omitempty"`
	Branch              string        `json:"branch,omitempty"`
	GoVersion           string        `json:"go_version,omitempty"`
	DockerImage         string        `json:"docker_image,omitempty"`
	CPULimit            string        `json:"cpu_limit,omitempty"`
	MemoryLimit         string        `json:"memory_limit,omitempty"`
	Language            string        `json:"language"`
	Corpus              string        `json:"corpus"`
	Sample              string        `json:"sample"`
	Mode                string        `json:"mode"`
	RunID               string        `json:"run_id,omitempty"`
	SourceSHA256        string        `json:"source_sha256,omitempty"`
	Bytes               int           `json:"bytes"`
	Iterations          int           `json:"iterations"`
	RequestedIterations int           `json:"requested_iterations,omitempty"`
	MedianNS            int64         `json:"median_ns"`
	MeanNS              int64         `json:"mean_ns"`
	P95NS               int64         `json:"p95_ns"`
	BOp                 int64         `json:"b_op"`
	AllocsOp            float64       `json:"allocs_op"`
	RSSKB               int64         `json:"rss_kb"`
	Parity              paritySummary `json:"parity"`
	Runtime             runtimeStats  `json:"runtime,omitempty"`
	Error               string        `json:"error,omitempty"`
	Blocker             string        `json:"blocker,omitempty"`
}

type paritySummary struct {
	NoError     bool   `json:"no_error"`
	SExpr       bool   `json:"sexpr"`
	Deep        bool   `json:"deep"`
	Highlight   *bool  `json:"highlight,omitempty"`
	Query       *bool  `json:"query,omitempty"`
	Incremental *bool  `json:"incremental,omitempty"`
	Compared    bool   `json:"compared,omitempty"`
	Error       string `json:"error,omitempty"`
	// GoHasError and GoStoppedEarly classify this corpus sample's Go parse
	// independently of the C reference, for the corpus-policy split:
	// a language's combined Go/C ratio conflates clean-parse throughput with
	// error-recovery throughput unless clean and error-bearing files are
	// scored separately. Clean also uses the C root: it requires
	// cgoharness.IsAcceptedFullSpanCleanGoTree (the parse did not stop early,
	// its root starts at or before the first non-padding byte and ends at
	// len(source), and neither the root nor any descendant is an ERROR node)
	// and that the Go root starts at the same byte as the C root.
	GoHasError     bool `json:"go_has_error,omitempty"`
	GoStoppedEarly bool `json:"go_stopped_early,omitempty"`
	Clean          bool `json:"clean"`
}

type runtimeStats struct {
	StopReason                            string        `json:"stop_reason,omitempty"`
	StopDiagnostic                        string        `json:"stop_diagnostic,omitempty"`
	SourceLen                             uint32        `json:"source_len,omitempty"`
	ExpectedEOFByte                       uint32        `json:"expected_eof_byte,omitempty"`
	RootEndByte                           uint32        `json:"root_end_byte,omitempty"`
	Truncated                             bool          `json:"truncated,omitempty"`
	TokenSourceEOFEarly                   bool          `json:"token_source_eof_early,omitempty"`
	LastTokenEndByte                      uint32        `json:"last_token_end_byte,omitempty"`
	LastTokenSymbol                       uint16        `json:"last_token_symbol,omitempty"`
	LastTokenWasEOF                       bool          `json:"last_token_was_eof,omitempty"`
	IterationLimit                        int           `json:"iteration_limit,omitempty"`
	StackDepthLimit                       int           `json:"stack_depth_limit,omitempty"`
	NodeLimit                             int           `json:"node_limit,omitempty"`
	MemoryBudgetBytes                     int64         `json:"memory_budget_bytes,omitempty"`
	MemoryBudgetStopSource                string        `json:"memory_budget_stop_source,omitempty"`
	RuntimeHeapGrowthB                    uint64        `json:"runtime_heap_growth_b,omitempty"`
	RuntimeSysGrowthB                     uint64        `json:"runtime_sys_growth_b,omitempty"`
	ScratchAllocatedB                     int64         `json:"scratch_allocated_b,omitempty"`
	ScratchBaselineB                      int64         `json:"scratch_baseline_b,omitempty"`
	EntryScratchAllocatedB                int64         `json:"entry_scratch_allocated_b,omitempty"`
	GSSScratchAllocatedB                  int64         `json:"gss_scratch_allocated_b,omitempty"`
	GSSScratchBaselineB                   int64         `json:"gss_scratch_baseline_b,omitempty"`
	MergeScratchAllocatedB                int64         `json:"merge_scratch_allocated_b,omitempty"`
	GSSSlabCount                          int           `json:"gss_slab_count,omitempty"`
	GSSNodesUsed                          int           `json:"gss_nodes_used,omitempty"`
	GSSNodesCapacity                      int           `json:"gss_nodes_capacity,omitempty"`
	GSSDemotions                          uint64        `json:"gss_demotions,omitempty"`
	GSSNodesDemoted                       uint64        `json:"gss_nodes_demoted,omitempty"`
	TransientScratchCheckpoints           uint64        `json:"transient_scratch_checkpoints,omitempty"`
	Tokens                                uint64        `json:"tokens,omitempty"`
	Iterations                            int           `json:"iterations,omitempty"`
	NodesAllocated                        int           `json:"nodes_allocated,omitempty"`
	FinalNodes                            uint64        `json:"final_nodes,omitempty"`
	GSSNodes                              uint64        `json:"gss_nodes,omitempty"`
	MaxStacksSeen                         int           `json:"max_stacks_seen,omitempty"`
	SingleStackIterations                 int           `json:"single_stack_iterations,omitempty"`
	MultiStackIterations                  int           `json:"multi_stack_iterations,omitempty"`
	SingleStackTokens                     uint64        `json:"single_stack_tokens,omitempty"`
	MultiStackTokens                      uint64        `json:"multi_stack_tokens,omitempty"`
	SingleStackGSSNodes                   uint64        `json:"single_stack_gss_nodes,omitempty"`
	MultiStackGSSNodes                    uint64        `json:"multi_stack_gss_nodes,omitempty"`
	MergeStacksIn                         uint64        `json:"merge_stacks_in,omitempty"`
	MergeStacksOut                        uint64        `json:"merge_stacks_out,omitempty"`
	MergeSlotsUsed                        uint64        `json:"merge_slots_used,omitempty"`
	GlobalCullStacksIn                    uint64        `json:"global_cull_stacks_in,omitempty"`
	GlobalCullStacksOut                   uint64        `json:"global_cull_stacks_out,omitempty"`
	ArenaLiveB                            int64         `json:"arena_live_b,omitempty"`
	ArenaCapacityB                        int64         `json:"arena_capacity_b,omitempty"`
	ArenaBaselineB                        int64         `json:"arena_baseline_b,omitempty"`
	ArenaNodeB                            int64         `json:"arena_node_b,omitempty"`
	ArenaChildB                           int64         `json:"arena_child_b,omitempty"`
	ArenaFieldB                           int64         `json:"arena_field_b,omitempty"`
	ArenaRawShapeB                        int64         `json:"arena_raw_shape_b,omitempty"`
	ArenaRawShapeChildB                   int64         `json:"arena_raw_shape_child_b,omitempty"`
	ArenaRawShapeHashCacheB               int64         `json:"arena_raw_shape_hash_cache_b,omitempty"`
	ArenaCapacityWaste                    uint64        `json:"arena_capacity_waste,omitempty"`
	FinalChildRangeDrains                 uint64        `json:"final_child_range_drains,omitempty"`
	PublicNodesMaterialized               uint64        `json:"public_nodes_materialized,omitempty"`
	DenseFallbacks                        uint64        `json:"dense_fallbacks,omitempty"`
	ResultSelectionNS                     int64         `json:"result_selection_ns,omitempty"`
	ResultBuildNS                         int64         `json:"result_build_ns,omitempty"`
	ResultCompatibilityNS                 int64         `json:"result_compatibility_ns,omitempty"`
	ResultParentLinkNS                    int64         `json:"result_parent_link_ns,omitempty"`
	ResultFinalizeRootNS                  int64         `json:"result_finalize_root_ns,omitempty"`
	ResultExtendTrailingNS                int64         `json:"result_extend_trailing_ns,omitempty"`
	ResultNormalizeRootNS                 int64         `json:"result_normalize_root_start_ns,omitempty"`
	TransientParentMatNS                  int64         `json:"transient_parent_materialize_ns,omitempty"`
	TransientChildMatNS                   int64         `json:"transient_child_materialize_ns,omitempty"`
	TransientChildSlicesAllocated         uint64        `json:"transient_child_slices_allocated,omitempty"`
	TransientChildPointersAllocated       uint64        `json:"transient_child_pointers_allocated,omitempty"`
	TransientChildSlicesMaterialized      uint64        `json:"transient_child_slices_materialized,omitempty"`
	TransientChildPointersMaterialized    uint64        `json:"transient_child_pointers_materialized,omitempty"`
	TransientParentNodesAllocated         uint64        `json:"transient_parent_nodes_allocated,omitempty"`
	TransientParentNodesMaterialized      uint64        `json:"transient_parent_nodes_materialized,omitempty"`
	NormalizationNS                       int64         `json:"normalization_ns,omitempty"`
	NormalizationPassesRun                uint64        `json:"normalization_passes_run,omitempty"`
	NormalizationNodes                    uint64        `json:"normalization_nodes_visited,omitempty"`
	NormalizationRewrites                 uint64        `json:"normalization_nodes_rewritten,omitempty"`
	NormalizationPasses                   *[]passStats  `json:"normalization_passes,omitempty"`
	ParseWallNS                           int64         `json:"parse_wall_ns,omitempty"`
	SetupParseNS                          int64         `json:"setup_parse_ns,omitempty"`
	TreeEditNS                            int64         `json:"tree_edit_ns,omitempty"`
	IncrementalReuseNS                    int64         `json:"incremental_reuse_ns,omitempty"`
	IncrementalReparseNS                  int64         `json:"incremental_reparse_ns,omitempty"`
	EditFixture                           string        `json:"edit_fixture,omitempty"`
	EditSelector                          string        `json:"edit_selector,omitempty"`
	EditKind                              string        `json:"edit_kind,omitempty"`
	EditReplacement                       string        `json:"edit_replacement,omitempty"`
	EditStartByte                         int           `json:"edit_start_byte,omitempty"`
	EditOldEndByte                        int           `json:"edit_old_end_byte,omitempty"`
	EditNewEndByte                        int           `json:"edit_new_end_byte,omitempty"`
	EditOriginalSHA256                    string        `json:"edit_original_sha256,omitempty"`
	EditedSHA256                          string        `json:"edited_sha256,omitempty"`
	ParserLoopNS                          int64         `json:"parser_loop_ns,omitempty"`
	TokenNextNS                           int64         `json:"token_next_ns,omitempty"`
	ActionDispatchNS                      int64         `json:"action_dispatch_ns,omitempty"`
	ActionLookupNS                        int64         `json:"action_lookup_ns,omitempty"`
	GLRMergeNS                            int64         `json:"glr_merge_ns,omitempty"`
	GLRCullNS                             int64         `json:"glr_cull_ns,omitempty"`
	ReduceRangeNS                         int64         `json:"reduce_range_ns,omitempty"`
	ReducePendingParentNS                 int64         `json:"reduce_pending_parent_ns,omitempty"`
	ReduceChildBuildNS                    int64         `json:"reduce_child_build_ns,omitempty"`
	ReduceParentBuildNS                   int64         `json:"reduce_parent_build_ns,omitempty"`
	ReduceSpanNS                          int64         `json:"reduce_span_ns,omitempty"`
	ReduceStackPushNS                     int64         `json:"reduce_stack_push_ns,omitempty"`
	ReduceNoTreeBuildNS                   int64         `json:"reduce_notree_build_ns,omitempty"`
	ActionExtraShiftNS                    int64         `json:"action_extra_shift_ns,omitempty"`
	ActionNoActionNS                      int64         `json:"action_no_action_ns,omitempty"`
	ActionNoActionRelexNS                 int64         `json:"action_no_action_relex_ns,omitempty"`
	ActionNoActionMissingNS               int64         `json:"action_no_action_missing_ns,omitempty"`
	ActionNoActionRecoverNS               int64         `json:"action_no_action_recover_ns,omitempty"`
	ActionNoActionErrorNS                 int64         `json:"action_no_action_error_ns,omitempty"`
	ActionConflictChoiceNS                int64         `json:"action_conflict_choice_ns,omitempty"`
	ActionConflictForkNS                  int64         `json:"action_conflict_fork_ns,omitempty"`
	ActionSingleShiftNS                   int64         `json:"action_single_shift_ns,omitempty"`
	ActionSingleReduceNS                  int64         `json:"action_single_reduce_ns,omitempty"`
	ActionSingleAcceptNS                  int64         `json:"action_single_accept_ns,omitempty"`
	ActionSingleRecoverNS                 int64         `json:"action_single_recover_ns,omitempty"`
	ActionSingleOtherNS                   int64         `json:"action_single_other_ns,omitempty"`
	QueryCaptures                         uint64        `json:"query_captures,omitempty"`
	QueryCount                            int           `json:"query_count,omitempty"`
	QueryNames                            []string      `json:"query_names,omitempty"`
	QueryCompileNS                        int64         `json:"query_compile_ns,omitempty"`
	QueryExecNS                           int64         `json:"query_exec_ns,omitempty"`
	QueryRootNS                           int64         `json:"query_root_ns,omitempty"`
	QueryCursorNS                         int64         `json:"query_cursor_ns,omitempty"`
	CursorNodes                           uint64        `json:"cursor_nodes,omitempty"`
	MergeCalls                            uint64        `json:"merge_calls,omitempty"`
	MergeDeadPruned                       uint64        `json:"merge_dead_pruned,omitempty"`
	MergeReplacements                     uint64        `json:"merge_replacements,omitempty"`
	StackEquivalentCalls                  uint64        `json:"stack_equivalent_calls,omitempty"`
	StackEquivalentTrue                   uint64        `json:"stack_equivalent_true,omitempty"`
	StackEquivDepthMismatch               uint64        `json:"stack_equiv_depth_mismatch,omitempty"`
	StackEquivHashMismatch                uint64        `json:"stack_equiv_hash_mismatch,omitempty"`
	StackEquivStateMismatch               uint64        `json:"stack_equiv_state_mismatch,omitempty"`
	StackEquivPayloadMismatch             uint64        `json:"stack_equiv_payload_mismatch,omitempty"`
	StackEquivEntryCompares               uint64        `json:"stack_equiv_entry_compares,omitempty"`
	StackEquivStateMismatchDepthSum       uint64        `json:"stack_equiv_state_mismatch_depth_sum,omitempty"`
	StackEquivStateMismatchMaxDepth       uint32        `json:"stack_equiv_state_mismatch_max_depth,omitempty"`
	StackEquivStateMismatchDepthBuckets   []uint64      `json:"stack_equiv_state_mismatch_depth_buckets,omitempty"`
	StackEquivPayloadMismatchDepthSum     uint64        `json:"stack_equiv_payload_mismatch_depth_sum,omitempty"`
	StackEquivPayloadMismatchMaxDepth     uint32        `json:"stack_equiv_payload_mismatch_max_depth,omitempty"`
	StackEquivPayloadMismatchDepthBuckets []uint64      `json:"stack_equiv_payload_mismatch_depth_buckets,omitempty"`
	StackEquivPayloadHeaderSigDiff        uint64        `json:"stack_equiv_payload_header_sig_diff,omitempty"`
	StackEquivPayloadHeaderSigSame        uint64        `json:"stack_equiv_payload_header_sig_same,omitempty"`
	StackEquivPayloadShallowSigDiff       uint64        `json:"stack_equiv_payload_shallow_sig_diff,omitempty"`
	StackEquivPayloadShallowSigSame       uint64        `json:"stack_equiv_payload_shallow_sig_same,omitempty"`
	StackEquivPairKeyed                   uint64        `json:"stack_equiv_pair_keyed,omitempty"`
	StackEquivPairUnkeyed                 uint64        `json:"stack_equiv_pair_unkeyed,omitempty"`
	StackEquivPairRepeats                 uint64        `json:"stack_equiv_pair_repeats,omitempty"`
	StackEquivPairRepeatTrue              uint64        `json:"stack_equiv_pair_repeat_true,omitempty"`
	StackEquivPairRepeatFalse             uint64        `json:"stack_equiv_pair_repeat_false,omitempty"`
	StackEquivPairRepeatMismatch          uint64        `json:"stack_equiv_pair_repeat_mismatch,omitempty"`
	StackEquivPairStores                  uint64        `json:"stack_equiv_pair_stores,omitempty"`
	MergeHeaderEqTotal                    uint64        `json:"merge_header_eq_total,omitempty"`
	MergeDeepTrue                         uint64        `json:"merge_deep_true,omitempty"`
	MergeDeepFalse                        uint64        `json:"merge_deep_false,omitempty"`
	MergeHeaderDeepDivergent              uint64        `json:"merge_header_deep_divergent,omitempty"`
	EquivCacheLookups                     uint64        `json:"equiv_cache_lookups,omitempty"`
	EquivCacheHits                        uint64        `json:"equiv_cache_hits,omitempty"`
	EquivCacheStores                      uint64        `json:"equiv_cache_stores,omitempty"`
	EquivCacheMisses                      uint64        `json:"equiv_cache_misses,omitempty"`
	EquivCacheTrueHits                    uint64        `json:"equiv_cache_true_hits,omitempty"`
	EquivCacheFalseHits                   uint64        `json:"equiv_cache_false_hits,omitempty"`
	EquivCacheEpochMisses                 uint64        `json:"equiv_cache_epoch_misses,omitempty"`
	EquivCacheKeyMisses                   uint64        `json:"equiv_cache_key_misses,omitempty"`
	EquivCacheVersionMisses               uint64        `json:"equiv_cache_version_misses,omitempty"`
	EquivSkipError                        uint64        `json:"equiv_skip_error,omitempty"`
	EquivSkipLeaf                         uint64        `json:"equiv_skip_leaf,omitempty"`
	EquivSkipFieldMismatch                uint64        `json:"equiv_skip_field_mismatch,omitempty"`
	EquivExactCalls                       uint64        `json:"equiv_exact_calls,omitempty"`
	EquivExactTrue                        uint64        `json:"equiv_exact_true,omitempty"`
	EquivExactPointerTrue                 uint64        `json:"equiv_exact_pointer_true,omitempty"`
	EquivExactNilMismatch                 uint64        `json:"equiv_exact_nil_mismatch,omitempty"`
	EquivExactHeaderMismatch              uint64        `json:"equiv_exact_header_mismatch,omitempty"`
	EquivExactChildMismatch               uint64        `json:"equiv_exact_child_mismatch,omitempty"`
	EquivExactTerminalCalls               uint64        `json:"equiv_exact_terminal_calls,omitempty"`
	EquivExactTerminalTrue                uint64        `json:"equiv_exact_terminal_true,omitempty"`
	EquivExactTerminalFalse               uint64        `json:"equiv_exact_terminal_false,omitempty"`
	EquivFrontierCalls                    uint64        `json:"equiv_frontier_calls,omitempty"`
	EquivFrontierTrue                     uint64        `json:"equiv_frontier_true,omitempty"`
	EquivExactChildCompares               uint64        `json:"equiv_exact_child_compares,omitempty"`
	EquivFrontierChildScans               uint64        `json:"equiv_frontier_child_scans,omitempty"`
	EquivFrontierCandidateCompares        uint64        `json:"equiv_frontier_candidate_compares,omitempty"`
	StackCompareCalls                     uint64        `json:"stack_compare_calls,omitempty"`
	ForkCount                             uint64        `json:"fork_count,omitempty"`
	ConflictRR                            uint64        `json:"conflict_rr,omitempty"`
	ConflictRS                            uint64        `json:"conflict_rs,omitempty"`
	ConflictOther                         uint64        `json:"conflict_other,omitempty"`
	LexBytes                              uint64        `json:"lex_bytes,omitempty"`
	LexTokens                             uint64        `json:"lex_tokens,omitempty"`
	ReduceChainSteps                      uint64        `json:"reduce_chain_steps,omitempty"`
	ReduceChainMaxLen                     uint64        `json:"reduce_chain_max_len,omitempty"`
	ReduceChainClassHits                  uint64        `json:"reduce_chain_class_hits,omitempty"`
	ReduceChainStopNoAction               uint64        `json:"reduce_chain_stop_no_action,omitempty"`
	ReduceChainStopMulti                  uint64        `json:"reduce_chain_stop_multi,omitempty"`
	ReduceChainStopShift                  uint64        `json:"reduce_chain_stop_shift,omitempty"`
	ReduceChainStopAccept                 uint64        `json:"reduce_chain_stop_accept,omitempty"`
	ReduceChainStopDead                   uint64        `json:"reduce_chain_stop_dead,omitempty"`
	ReduceChainStopCycle                  uint64        `json:"reduce_chain_stop_cycle,omitempty"`
	ReduceChainStopLimit                  uint64        `json:"reduce_chain_stop_limit,omitempty"`
	ReduceChainHintCandidates             uint64        `json:"reduce_chain_hint_candidates,omitempty"`
	ReduceChainHintTaken                  uint64        `json:"reduce_chain_hint_taken,omitempty"`
	ReduceChainHintSteps                  uint64        `json:"reduce_chain_hint_steps,omitempty"`
	ReduceChainHintTerminalOK             uint64        `json:"reduce_chain_hint_terminal_ok,omitempty"`
	ReduceChainHintTerminalMismatch       uint64        `json:"reduce_chain_hint_terminal_mismatch,omitempty"`
	ReduceChainHintLimit                  uint64        `json:"reduce_chain_hint_limit,omitempty"`
	ReduceChainHintDead                   uint64        `json:"reduce_chain_hint_dead,omitempty"`
	ReduceChainHintUnexpected             uint64        `json:"reduce_chain_hint_unexpected_action,omitempty"`
	ParentChildPointers                   uint64        `json:"parent_child_pointers,omitempty"`
	ReduceChildrenFastGSS                 uint64        `json:"reduce_children_fast_gss,omitempty"`
	ReduceChildrenAllVisible              uint64        `json:"reduce_children_all_visible,omitempty"`
	ReduceChildrenScratch                 uint64        `json:"reduce_children_scratch,omitempty"`
	ReduceScratchNoAlias                  uint64        `json:"reduce_scratch_no_alias,omitempty"`
	ReduceScratchGeneral                  uint64        `json:"reduce_scratch_general,omitempty"`
	ReduceForkCalls                       uint64        `json:"reduce_fork_calls,omitempty"`
	ReduceForkWindows                     uint64        `json:"reduce_fork_windows,omitempty"`
	ReduceForkMaxWindows                  uint64        `json:"reduce_fork_max_windows,omitempty"`
	PostReduceMergeAttempts               uint64        `json:"post_reduce_merge_attempts,omitempty"`
	PostReduceMergePrimarySuccesses       uint64        `json:"post_reduce_merge_primary_successes,omitempty"`
	PostReduceMergePendingSuccesses       uint64        `json:"post_reduce_merge_pending_successes,omitempty"`
	PostReduceMergeDisabledSkips          uint64        `json:"post_reduce_merge_disabled_skips,omitempty"`
	PostReduceMergeFinalizationRiskSkips  uint64        `json:"post_reduce_merge_finalization_risk_skips,omitempty"`
	PendingForkStackAppends               uint64        `json:"pending_fork_stack_appends,omitempty"`
	PendingForkStacksMaxLen               uint64        `json:"pending_fork_stacks_max_len,omitempty"`
	ForestReduceCalls                     uint64        `json:"forest_reduce_calls,omitempty"`
	ForestReduceZero                      uint64        `json:"forest_reduce_zero,omitempty"`
	ForestReduceLinearNoExtras            uint64        `json:"forest_reduce_linear_no_extras,omitempty"`
	ForestReduceDFS                       uint64        `json:"forest_reduce_dfs,omitempty"`
	ForestReduceDFSLinks                  uint64        `json:"forest_reduce_dfs_links,omitempty"`
	ForestReduceDFSMultiLinkSteps         uint64        `json:"forest_reduce_dfs_multilink_steps,omitempty"`
	ForestReduceDFSExtraLinks             uint64        `json:"forest_reduce_dfs_extra_links,omitempty"`
	ForestReduceDFSVisits                 uint64        `json:"forest_reduce_dfs_visits,omitempty"`
	ForestReduceDFSPathEntries            uint64        `json:"forest_reduce_dfs_path_entries,omitempty"`
	ForestReduceGotoHits                  uint64        `json:"forest_reduce_goto_hits,omitempty"`
	ForestReduceGotoMisses                uint64        `json:"forest_reduce_goto_misses,omitempty"`
	ForestReduceMaxPathLen                uint64        `json:"forest_reduce_max_path_len,omitempty"`
	ForestReduceMaxChildCount             uint64        `json:"forest_reduce_max_child_count,omitempty"`
	ForestCoalesceCalls                   uint64        `json:"forest_coalesce_calls,omitempty"`
	ForestCoalesceNewNodes                uint64        `json:"forest_coalesce_new_nodes,omitempty"`
	ForestCoalesceLinkAppends             uint64        `json:"forest_coalesce_link_appends,omitempty"`
	ForestCoalesceDedupHits               uint64        `json:"forest_coalesce_dedup_hits,omitempty"`
	ForestCoalesceDedupReplacements       uint64        `json:"forest_coalesce_dedup_replacements,omitempty"`
	ForestCoalescePreCapDrops             uint64        `json:"forest_coalesce_precap_drops,omitempty"`
	ForestCoalesceCapDrops                uint64        `json:"forest_coalesce_cap_drops,omitempty"`
	ForestCoalesceCapReplacements         uint64        `json:"forest_coalesce_cap_replacements,omitempty"`
	ReduceChildFastGSS                    *pathStats    `json:"reduce_child_fast_gss,omitempty"`
	ReduceChildAllVisible                 *pathStats    `json:"reduce_child_all_visible,omitempty"`
	ReduceChildScratchGeneral             *pathStats    `json:"reduce_child_scratch_general,omitempty"`
	ReduceChildScratchNoAlias             *pathStats    `json:"reduce_child_scratch_no_alias,omitempty"`
	NoTreeReduceNodes                     uint64        `json:"notree_reduce_nodes,omitempty"`
	NoTreeLeafNodes                       uint64        `json:"notree_leaf_nodes,omitempty"`
	CloneTreePublicNodes                  uint64        `json:"clone_tree_public_nodes,omitempty"`
	CloneOffsetPublicNodes                uint64        `json:"clone_offset_public_nodes,omitempty"`
	NodeEditCompactRefs                   uint64        `json:"node_edit_compact_refs,omitempty"`
	NodeEditPublicFallbacks               uint64        `json:"node_edit_public_fallbacks,omitempty"`
	MutationChildRefCOW                   uint64        `json:"mutation_child_ref_cow,omitempty"`
	HotAmbiguities                        []hotGLRState `json:"hot_ambiguities,omitempty"`
	HotReduceChains                       []hotGLRState `json:"hot_reduce_chains,omitempty"`
	HotReduceChainRuns                    []hotGLRState `json:"hot_reduce_chain_runs,omitempty"`
	HotMergeStates                        []hotGLRState `json:"hot_merge_states,omitempty"`
	HotEquivStates                        []hotGLRState `json:"hot_equiv_states,omitempty"`
}

type pathStats struct {
	SlicesAllocated   uint64 `json:"slices_allocated,omitempty"`
	SlicesRetained    uint64 `json:"slices_retained,omitempty"`
	SlicesDropped     uint64 `json:"slices_dropped,omitempty"`
	PointersAllocated uint64 `json:"pointers_allocated,omitempty"`
	PointersRetained  uint64 `json:"pointers_retained,omitempty"`
	PointersDropped   uint64 `json:"pointers_dropped,omitempty"`
}

type hotGLRState struct {
	State                                 uint32         `json:"state"`
	Lookahead                             uint16         `json:"lookahead,omitempty"`
	LookaheadName                         string         `json:"lookahead_name,omitempty"`
	ActionCount                           uint8          `json:"action_count,omitempty"`
	ShiftCount                            uint8          `json:"shift_count,omitempty"`
	ReduceCount                           uint8          `json:"reduce_count,omitempty"`
	ReduceSymbol                          uint16         `json:"reduce_symbol,omitempty"`
	ReduceSymbolName                      string         `json:"reduce_symbol_name,omitempty"`
	ChildCount                            uint8          `json:"child_count,omitempty"`
	ProductionID                          uint16         `json:"production_id,omitempty"`
	Hits                                  uint64         `json:"hits,omitempty"`
	Forks                                 uint64         `json:"forks,omitempty"`
	MultiStackHits                        uint64         `json:"multi_stack_hits,omitempty"`
	StackInTotal                          uint64         `json:"stack_in_total,omitempty"`
	StackInMax                            int            `json:"stack_in_max,omitempty"`
	ReduceChainHits                       uint64         `json:"reduce_chain_hits,omitempty"`
	ReduceChainSteps                      uint64         `json:"reduce_chain_steps,omitempty"`
	ReduceChainMaxLen                     int            `json:"reduce_chain_max_len,omitempty"`
	ReduceChainNS                         int64          `json:"reduce_chain_ns,omitempty"`
	ReduceChainRuns                       uint64         `json:"reduce_chain_runs,omitempty"`
	ReduceChainClassHits                  uint64         `json:"reduce_chain_class_hits,omitempty"`
	ReduceChainStopNoAction               uint64         `json:"reduce_chain_stop_no_action,omitempty"`
	ReduceChainStopMulti                  uint64         `json:"reduce_chain_stop_multi,omitempty"`
	ReduceChainStopShift                  uint64         `json:"reduce_chain_stop_shift,omitempty"`
	ReduceChainStopAccept                 uint64         `json:"reduce_chain_stop_accept,omitempty"`
	ReduceChainStopDead                   uint64         `json:"reduce_chain_stop_dead,omitempty"`
	ReduceChainStopCycle                  uint64         `json:"reduce_chain_stop_cycle,omitempty"`
	ReduceChainStopLimit                  uint64         `json:"reduce_chain_stop_limit,omitempty"`
	ReduceChainTerminalState              uint32         `json:"reduce_chain_terminal_state,omitempty"`
	ReduceChainTerminalActionClass        uint8          `json:"reduce_chain_terminal_action_class,omitempty"`
	ReduceChainTerminalActionName         string         `json:"reduce_chain_terminal_action_name,omitempty"`
	ActionNS                              int64          `json:"action_ns,omitempty"`
	ExtraShiftNS                          int64          `json:"extra_shift_ns,omitempty"`
	NoActionNS                            int64          `json:"no_action_ns,omitempty"`
	ConflictChoiceNS                      int64          `json:"conflict_choice_ns,omitempty"`
	ConflictForkNS                        int64          `json:"conflict_fork_ns,omitempty"`
	SingleShiftNS                         int64          `json:"single_shift_ns,omitempty"`
	SingleReduceNS                        int64          `json:"single_reduce_ns,omitempty"`
	SingleAcceptNS                        int64          `json:"single_accept_ns,omitempty"`
	SingleRecoverNS                       int64          `json:"single_recover_ns,omitempty"`
	SingleOtherNS                         int64          `json:"single_other_ns,omitempty"`
	MergeCalls                            uint64         `json:"merge_calls,omitempty"`
	MergeStacksIn                         uint64         `json:"merge_stacks_in,omitempty"`
	MergeStacksOut                        uint64         `json:"merge_stacks_out,omitempty"`
	MergeStacksInMax                      int            `json:"merge_stacks_in_max,omitempty"`
	MergeStacksOutMax                     int            `json:"merge_stacks_out_max,omitempty"`
	EquivCacheLookups                     uint64         `json:"equiv_cache_lookups,omitempty"`
	EquivCacheHits                        uint64         `json:"equiv_cache_hits,omitempty"`
	EquivCacheStores                      uint64         `json:"equiv_cache_stores,omitempty"`
	EquivCacheMisses                      uint64         `json:"equiv_cache_misses,omitempty"`
	EquivCacheTrueHits                    uint64         `json:"equiv_cache_true_hits,omitempty"`
	EquivCacheFalseHits                   uint64         `json:"equiv_cache_false_hits,omitempty"`
	EquivCacheKeyMisses                   uint64         `json:"equiv_cache_key_misses,omitempty"`
	EquivCacheEpochMisses                 uint64         `json:"equiv_cache_epoch_misses,omitempty"`
	EquivCacheVersionMisses               uint64         `json:"equiv_cache_version_misses,omitempty"`
	StackEquivCalls                       uint64         `json:"stack_equiv_calls,omitempty"`
	StackEquivTrue                        uint64         `json:"stack_equiv_true,omitempty"`
	StackEquivDepthMismatch               uint64         `json:"stack_equiv_depth_mismatch,omitempty"`
	StackEquivHashMismatch                uint64         `json:"stack_equiv_hash_mismatch,omitempty"`
	StackEquivStateMismatch               uint64         `json:"stack_equiv_state_mismatch,omitempty"`
	StackEquivPayloadMismatch             uint64         `json:"stack_equiv_payload_mismatch,omitempty"`
	StackEquivEntryCompares               uint64         `json:"stack_equiv_entry_compares,omitempty"`
	StackEquivStateMismatchDepthSum       uint64         `json:"stack_equiv_state_mismatch_depth_sum,omitempty"`
	StackEquivStateMismatchMaxDepth       uint32         `json:"stack_equiv_state_mismatch_max_depth,omitempty"`
	StackEquivStateMismatchDepthBuckets   []uint64       `json:"stack_equiv_state_mismatch_depth_buckets,omitempty"`
	StackEquivPayloadMismatchDepthSum     uint64         `json:"stack_equiv_payload_mismatch_depth_sum,omitempty"`
	StackEquivPayloadMismatchMaxDepth     uint32         `json:"stack_equiv_payload_mismatch_max_depth,omitempty"`
	StackEquivPayloadMismatchDepthBuckets []uint64       `json:"stack_equiv_payload_mismatch_depth_buckets,omitempty"`
	StackEquivPayloadHeaderSigDiff        uint64         `json:"stack_equiv_payload_header_sig_diff,omitempty"`
	StackEquivPayloadHeaderSigSame        uint64         `json:"stack_equiv_payload_header_sig_same,omitempty"`
	StackEquivPayloadShallowSigDiff       uint64         `json:"stack_equiv_payload_shallow_sig_diff,omitempty"`
	StackEquivPayloadShallowSigSame       uint64         `json:"stack_equiv_payload_shallow_sig_same,omitempty"`
	StackEquivPairKeyed                   uint64         `json:"stack_equiv_pair_keyed,omitempty"`
	StackEquivPairUnkeyed                 uint64         `json:"stack_equiv_pair_unkeyed,omitempty"`
	StackEquivPairRepeats                 uint64         `json:"stack_equiv_pair_repeats,omitempty"`
	StackEquivPairRepeatTrue              uint64         `json:"stack_equiv_pair_repeat_true,omitempty"`
	StackEquivPairRepeatFalse             uint64         `json:"stack_equiv_pair_repeat_false,omitempty"`
	StackEquivPairRepeatMismatch          uint64         `json:"stack_equiv_pair_repeat_mismatch,omitempty"`
	StackEquivPairStores                  uint64         `json:"stack_equiv_pair_stores,omitempty"`
	MergeHeaderEqTotal                    uint64         `json:"merge_header_eq_total,omitempty"`
	MergeDeepTrue                         uint64         `json:"merge_deep_true,omitempty"`
	MergeDeepFalse                        uint64         `json:"merge_deep_false,omitempty"`
	MergeHeaderDeepDivergent              uint64         `json:"merge_header_deep_divergent,omitempty"`
	EquivSkipError                        uint64         `json:"equiv_skip_error,omitempty"`
	EquivSkipLeaf                         uint64         `json:"equiv_skip_leaf,omitempty"`
	EquivSkipFieldMismatch                uint64         `json:"equiv_skip_field_mismatch,omitempty"`
	EquivExactCalls                       uint64         `json:"equiv_exact_calls,omitempty"`
	EquivExactTrue                        uint64         `json:"equiv_exact_true,omitempty"`
	EquivExactPointerTrue                 uint64         `json:"equiv_exact_pointer_true,omitempty"`
	EquivExactNilMismatch                 uint64         `json:"equiv_exact_nil_mismatch,omitempty"`
	EquivExactHeaderMismatch              uint64         `json:"equiv_exact_header_mismatch,omitempty"`
	EquivExactChildMismatch               uint64         `json:"equiv_exact_child_mismatch,omitempty"`
	EquivExactTerminalCalls               uint64         `json:"equiv_exact_terminal_calls,omitempty"`
	EquivExactTerminalTrue                uint64         `json:"equiv_exact_terminal_true,omitempty"`
	EquivExactTerminalFalse               uint64         `json:"equiv_exact_terminal_false,omitempty"`
	EquivFrontierCalls                    uint64         `json:"equiv_frontier_calls,omitempty"`
	EquivFrontierTrue                     uint64         `json:"equiv_frontier_true,omitempty"`
	EquivExactChildCompares               uint64         `json:"equiv_exact_child_compares,omitempty"`
	EquivFrontierChildScans               uint64         `json:"equiv_frontier_child_scans,omitempty"`
	EquivFrontierCandidateCompares        uint64         `json:"equiv_frontier_candidate_compares,omitempty"`
	Actions                               []hotGLRAction `json:"actions,omitempty"`
}

type passStats struct {
	Name     string `json:"name,omitempty"`
	Checked  uint64 `json:"checked,omitempty"`
	Run      uint64 `json:"run,omitempty"`
	NS       int64  `json:"ns,omitempty"`
	Nodes    uint64 `json:"nodes_visited,omitempty"`
	Rewrites uint64 `json:"nodes_rewritten,omitempty"`
}

type hotGLRAction struct {
	Type              uint8  `json:"type"`
	TypeName          string `json:"type_name,omitempty"`
	State             uint32 `json:"state,omitempty"`
	Symbol            uint16 `json:"symbol,omitempty"`
	SymbolName        string `json:"symbol_name,omitempty"`
	ChildCount        uint8  `json:"child_count,omitempty"`
	DynamicPrecedence int16  `json:"dynamic_precedence,omitempty"`
	ProductionID      uint16 `json:"production_id,omitempty"`
	Extra             bool   `json:"extra,omitempty"`
	Repetition        bool   `json:"repetition,omitempty"`
}

type runMeasurement struct {
	durations []int64
	bytes     uint64
	allocs    uint64
	runtime   runtimeStats
	err       error
}

type queryCapture struct {
	Name      string
	Type      string
	Named     bool
	StartByte uint32
	EndByte   uint32
	Text      string
}

type queryMatch struct {
	PatternIndex int
	Captures     []queryCapture
}

type metadata struct {
	Schema              string                          `json:"schema"`
	Repo                string                          `json:"repo,omitempty"`
	Commit              string                          `json:"commit,omitempty"`
	Branch              string                          `json:"branch,omitempty"`
	Dirty               string                          `json:"dirty,omitempty"`
	GoVersion           string                          `json:"go_version"`
	DockerImage         string                          `json:"docker_image,omitempty"`
	CPULimit            string                          `json:"cpu_limit,omitempty"`
	MemoryLimit         string                          `json:"memory_limit,omitempty"`
	Modes               []string                        `json:"modes"`
	Languages           []string                        `json:"languages"`
	Count               int                             `json:"count"`
	GateOnly            bool                            `json:"gate_only"`
	ArenaBreakdown      bool                            `json:"arena_breakdown,omitempty"`
	HotShapeLimit       int                             `json:"hot_shape_limit,omitempty"`
	EquivCounters       bool                            `json:"equiv_counters,omitempty"`
	RuntimeAudit        bool                            `json:"runtime_audit,omitempty"`
	ReduceTiming        bool                            `json:"reduce_timing,omitempty"`
	ActionTiming        bool                            `json:"action_timing,omitempty"`
	CorpusManifest      string                          `json:"corpus_manifest,omitempty"`
	CorpusManifestSHA   string                          `json:"corpus_manifest_sha256,omitempty"`
	QueryManifest       string                          `json:"query_manifest,omitempty"`
	QueryManifestSHA    string                          `json:"query_manifest_sha256,omitempty"`
	EditManifest        string                          `json:"edit_manifest,omitempty"`
	EditManifestSHA     string                          `json:"edit_manifest_sha256,omitempty"`
	Environment         map[string]string               `json:"environment,omitempty"`
	GeneratedAtUTC      string                          `json:"generated_at_utc"`
	TotalSamples        int                             `json:"total_samples"`
	TotalRows           int                             `json:"total_rows"`
	ParityFailures      int                             `json:"parity_failures"`
	RequiredParityLangs []string                        `json:"required_parity_languages,omitempty"`
	RequiredParityFails int                             `json:"required_parity_failures,omitempty"`
	ModeFailures        int                             `json:"mode_failures"`
	UnsupportedSamples  int                             `json:"unsupported_samples"`
	EditNotApplicable   int                             `json:"edit_not_applicable_samples,omitempty"`
	ParseOnlyGate       bool                            `json:"parse_only_gate,omitempty"`
	PhaseTiming         bool                            `json:"phase_timing,omitempty"`
	ParityCoverage      map[string]parityCoverageCounts `json:"parity_coverage,omitempty"`
}

type parityCoverageCounts struct {
	Expected    int `json:"expected"`
	Available   int `json:"available"`
	Attempted   int `json:"attempted"`
	Compared    int `json:"compared"`
	Failed      int `json:"failed"`
	SetupFailed int `json:"setup_failed"`
}

const defaultModesFlag = "cgo_full,go_full"

var supportedModes = []string{"cgo_full", "go_full", "go_parse_query", "go_cursor_walk", "go_sexpr", "go_parent_sibling", "go_edit", "go_noop_incremental"}

var retiredModes = map[string]bool{"go_no_tree": true, "go_no_compat": true}

var resolvedPhaseTiming bool

var queryPhaseNow = time.Now

var pointAtByteCalls int

var errEditTargetAbsent = errors.New("edit target absent")

var editMeasureStageHook func(stage string)

func notifyEditStage(stage string) {
	if editMeasureStageHook != nil {
		editMeasureStageHook(stage)
	}
}

func validateModes(modes []string) error {
	supported := make(map[string]bool, len(supportedModes))
	for _, m := range supportedModes {
		supported[m] = true
	}
	for _, mode := range modes {
		if retiredModes[mode] {
			return fmt.Errorf("mode %q is unavailable: it has no distinct implementation; supported modes: %s", mode, strings.Join(supportedModes, ","))
		}
		if !supported[mode] {
			return fmt.Errorf("unsupported mode %q; supported modes: %s", mode, strings.Join(supportedModes, ","))
		}
	}
	return nil
}

func validateInstrumentationAdmission(arenaBreakdown, equivCounters, runtimeAudit, reduceTiming, actionTiming bool) error {
	var unsupported []string
	if arenaBreakdown {
		unsupported = append(unsupported, "--arena-breakdown")
	}
	if equivCounters {
		unsupported = append(unsupported, "--equiv-counters")
	}
	if runtimeAudit {
		unsupported = append(unsupported, "--runtime-audit")
	}
	if reduceTiming {
		unsupported = append(unsupported, "--reduce-timing")
	}
	if actionTiming {
		unsupported = append(unsupported, "--action-timing")
	}
	if len(unsupported) > 0 {
		return fmt.Errorf("unsupported instrumentation %s: these flags have no effect in this harness; supported instrumentation: --hot-shapes, --phase-timing", strings.Join(unsupported, ","))
	}
	return nil
}

// validateTimingEnvAdmission rejects --reduce-timing/--action-timing when
// they are enabled through GOT_PARSE_REDUCE_TIMING/GOT_PARSE_ACTION_TIMING,
// which resolveTimingBool would otherwise OR into the flag values after the
// early flag admission check.
func validateTimingEnvAdmission(reduceTiming, actionTiming bool) error {
	resolvedReduce, err := resolveTimingBool(reduceTiming, "GOT_PARSE_REDUCE_TIMING")
	if err != nil {
		return err
	}
	resolvedAction, err := resolveTimingBool(actionTiming, "GOT_PARSE_ACTION_TIMING")
	if err != nil {
		return err
	}
	return validateInstrumentationAdmission(false, false, false, resolvedReduce, resolvedAction)
}

func parseTimingBoolValue(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "0", "false":
		return false, nil
	case "1", "true":
		return true, nil
	default:
		return false, fmt.Errorf("unsupported boolean value %q: want 0, 1, true, or false", raw)
	}
}

func resolveTimingBool(flagEnabled bool, envName string) (bool, error) {
	raw, ok := os.LookupEnv(envName)
	if !ok {
		return flagEnabled, nil
	}
	v, err := parseTimingBoolValue(raw)
	if err != nil {
		return false, fmt.Errorf("%s: %w", envName, err)
	}
	return flagEnabled || v, nil
}

func missingRequiredLangs(required, selected []string) []string {
	sel := make(map[string]struct{}, len(selected))
	for _, l := range selected {
		sel[l] = struct{}{}
	}
	seen := map[string]struct{}{}
	var missing []string
	for _, l := range required {
		if _, dup := seen[l]; dup {
			continue
		}
		seen[l] = struct{}{}
		if _, ok := sel[l]; !ok {
			missing = append(missing, l)
		}
	}
	return missing
}

func validateRequiredLangs(required, selected []string) error {
	missing := missingRequiredLangs(required, selected)
	if len(missing) > 0 {
		return fmt.Errorf("required parity language(s) %s not selected (selected: %s)", strings.Join(missing, ","), strings.Join(selected, ","))
	}
	return nil
}

type parityCoverage struct {
	required      map[string]struct{}
	requiredOrder []string
	counts        map[string]*parityCoverageCounts
	lastError     map[string]string
}

func newParityCoverage(required []string, samples []sample) *parityCoverage {
	c := &parityCoverage{
		required:  map[string]struct{}{},
		counts:    map[string]*parityCoverageCounts{},
		lastError: map[string]string{},
	}
	for _, l := range required {
		if _, dup := c.required[l]; dup {
			continue
		}
		c.required[l] = struct{}{}
		c.requiredOrder = append(c.requiredOrder, l)
		c.ensure(l)
	}
	for _, s := range samples {
		cnt := c.ensure(s.Language)
		cnt.Expected++
		cnt.Available++
	}
	return c
}

func (c *parityCoverage) ensure(lang string) *parityCoverageCounts {
	if c.counts[lang] == nil {
		c.counts[lang] = &parityCoverageCounts{}
	}
	return c.counts[lang]
}

func (c *parityCoverage) recordSetupFailure(lang string, err error) {
	cnt := c.ensure(lang)
	cnt.Attempted++
	cnt.SetupFailed++
	cnt.Failed++
	if err != nil {
		c.lastError[lang] = err.Error()
	}
}

func (c *parityCoverage) recordParity(lang string, parity paritySummary) {
	cnt := c.ensure(lang)
	cnt.Attempted++
	if parity.Compared {
		cnt.Compared++
	}
	if parity.Error != "" {
		cnt.Failed++
		c.lastError[lang] = parity.Error
	}
}

func (c *parityCoverage) totalCompared() int {
	total := 0
	for _, cnt := range c.counts {
		total += cnt.Compared
	}
	return total
}

func (c *parityCoverage) snapshot() map[string]parityCoverageCounts {
	out := make(map[string]parityCoverageCounts, len(c.counts))
	for lang, cnt := range c.counts {
		out[lang] = *cnt
	}
	return out
}

func (c *parityCoverage) validate(_ bool) error {
	var problems []string
	for _, lang := range c.requiredOrder {
		cnt := c.counts[lang]
		if cnt == nil {
			cnt = &parityCoverageCounts{}
		}
		detail := ""
		if c.lastError[lang] != "" {
			detail = fmt.Sprintf(" last_error=%q", c.lastError[lang])
		}
		switch {
		case cnt.Expected == 0:
			problems = append(problems, fmt.Sprintf("required language %q: no corpus samples collected (expected=0 available=%d attempted=%d compared=%d)%s", lang, cnt.Available, cnt.Attempted, cnt.Compared, detail))
		case cnt.Available == 0:
			problems = append(problems, fmt.Sprintf("required language %q: no available corpus samples (expected=%d attempted=%d compared=%d)%s", lang, cnt.Expected, cnt.Attempted, cnt.Compared, detail))
		case cnt.Attempted == 0:
			problems = append(problems, fmt.Sprintf("required language %q: parity never attempted (expected=%d available=%d compared=0)%s", lang, cnt.Expected, cnt.Available, detail))
		case cnt.Compared == 0:
			problems = append(problems, fmt.Sprintf("required language %q: zero completed parity comparisons (expected=%d available=%d attempted=%d setup_failed=%d)%s", lang, cnt.Expected, cnt.Available, cnt.Attempted, cnt.SetupFailed, detail))
		case cnt.Failed > 0:
			problems = append(problems, fmt.Sprintf("required language %q: %d parity failure(s) (expected=%d available=%d attempted=%d compared=%d setup_failed=%d)%s", lang, cnt.Failed, cnt.Expected, cnt.Available, cnt.Attempted, cnt.Compared, cnt.SetupFailed, detail))
		}
	}
	if c.totalCompared() == 0 && len(problems) == 0 {
		problems = append(problems, "completed zero parity comparisons")
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	return nil
}

func (c *parityCoverage) requirementError() error {
	return c.validate(false)
}

func validateQueryManifest(m queryManifest) error {
	for i, q := range m.Queries {
		if q.Language == "" {
			return fmt.Errorf("query manifest entry %d (name %q): empty language", i, q.Name)
		}
		if q.Name == "" {
			return fmt.Errorf("query manifest entry for language %q: empty query name", q.Language)
		}
		if strings.TrimSpace(q.Query) == "" {
			return fmt.Errorf("query manifest entry for language %q query %q: empty query text", q.Language, q.Name)
		}
	}
	return nil
}

func validateDeclaredQueries(queries []querySpec) error {
	seen := map[string]struct{}{}
	for _, q := range queries {
		if _, dup := seen[q.Name]; dup {
			return fmt.Errorf("duplicate query name %q for language %q", q.Name, q.Language)
		}
		seen[q.Name] = struct{}{}
	}
	return nil
}

func queryNames(queries []querySpec) []string {
	names := make([]string, 0, len(queries))
	for _, q := range queries {
		names = append(names, q.Name)
	}
	return names
}

func writeDiagnosticOutputs(outDir string, rows []reportRow, langs []string) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return
	}
	if f, err := os.Create(filepath.Join(outDir, "results.jsonl")); err == nil {
		enc := json.NewEncoder(f)
		enc.SetEscapeHTML(false)
		for _, row := range rows {
			_ = enc.Encode(row)
		}
		_ = f.Close()
	}
	_ = os.WriteFile(filepath.Join(outDir, "summary.md"), []byte(renderSummary(rows, langs)), 0o644)
}

func main() {
	var (
		langsFlag         string
		modesFlag         string
		corpusFlag        string
		queryFlag         string
		editFlag          string
		outFlag           string
		repoRootFlag      string
		requireParityFlag string
		countFlag         int
		allowParityFail   bool
		timeParityFails   bool
		gateOnly          bool
		parseOnlyGate     bool
		arenaBreakdown    bool
		phaseTiming       bool
		hotShapeLimit     int
		equivCounters     bool
		runtimeAudit      bool
		reduceTiming      bool
		actionTiming      bool
	)
	flag.StringVar(&langsFlag, "langs", "go,python,rust,java,c", "comma-separated languages to include")
	flag.StringVar(&modesFlag, "modes", defaultModesFlag, "comma-separated modes")
	flag.StringVar(&corpusFlag, "corpus", "cgo_harness/corpus_manifest.json", "corpus manifest path")
	flag.StringVar(&queryFlag, "queries", "cgo_harness/query_manifest.json", "query manifest path")
	flag.StringVar(&editFlag, "edits", "cgo_harness/edit_fixtures.json", "edit fixture manifest path")
	flag.StringVar(&outFlag, "out", "harness_out/parse_gap/latest", "output directory")
	flag.StringVar(&repoRootFlag, "repo-root", "", "repository root; autodetected when empty")
	flag.StringVar(&requireParityFlag, "require-parity-langs", "", "comma-separated languages that must pass the selected parity gate even when --allow-parity-fail is set")
	flag.IntVar(&countFlag, "count", 10, "iterations per sample/mode")
	flag.BoolVar(&allowParityFail, "allow-parity-fail", false, "write parity failures but exit zero")
	flag.BoolVar(&timeParityFails, "time-parity-failures", false, "run timing modes even when correctness gates fail")
	flag.BoolVar(&gateOnly, "gate-only", false, "run only parse/highlight/query correctness gates and skip timing modes")
	flag.BoolVar(&parseOnlyGate, "parse-only-gate", false, "run only parse tree parity in correctness gates; skip highlight/query parity")
	flag.BoolVar(&arenaBreakdown, "arena-breakdown", false, "enable detailed gotreesitter arena breakdown while measuring")
	flag.BoolVar(&phaseTiming, "phase-timing", false, "enable query phase timing while measuring; times query phases only")
	flag.IntVar(&hotShapeLimit, "hot-shapes", 0, "include top-N GLR fork/reduce/merge hot-shape rows in runtime JSON")
	flag.BoolVar(&equivCounters, "equiv-counters", false, "enable lightweight GLR equivalence attribution counters")
	flag.BoolVar(&runtimeAudit, "runtime-audit", false, "enable heavyweight survivor/runtime audit counters while measuring")
	flag.BoolVar(&reduceTiming, "reduce-timing", false, "unsupported (rejected): enable reduce subphase timing while measuring")
	flag.BoolVar(&actionTiming, "action-timing", false, "unsupported (rejected): enable action-dispatch subphase timing while measuring")
	flag.Parse()

	if countFlag <= 0 {
		fatalf("--count must be > 0")
	}
	repoRoot, err := resolveRepoRoot(repoRootFlag)
	if err != nil {
		fatalf("resolve repo root: %v", err)
	}
	langs := splitCSV(langsFlag)
	if len(langs) == 0 {
		fatalf("no languages selected")
	}
	requiredParityLangs := splitCSV(requireParityFlag)
	requiredParity := make(map[string]struct{}, len(requiredParityLangs))
	for _, lang := range requiredParityLangs {
		requiredParity[lang] = struct{}{}
	}
	modes := splitCSV(modesFlag)
	if len(modes) == 0 && !gateOnly {
		fatalf("no modes selected")
	}
	if err := validateModes(modes); err != nil {
		fatalf("%v", err)
	}
	if err := validateInstrumentationAdmission(arenaBreakdown, equivCounters, runtimeAudit, reduceTiming, actionTiming); err != nil {
		fatalf("%v", err)
	}
	outDir := resolvePath(repoRoot, outFlag)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		fatalf("create output dir: %v", err)
	}
	if err := validateRequiredLangs(requiredParityLangs, langs); err != nil {
		commonEarly := commonRowFields(repoRoot)
		var diagRows []reportRow
		for _, lang := range missingRequiredLangs(requiredParityLangs, langs) {
			diagRows = append(diagRows, errorRow(commonEarly, sample{Language: lang, Set: "required_coverage", RelPath: "<missing required language>"}, "required_coverage", countFlag, err))
		}
		writeDiagnosticOutputs(outDir, diagRows, langs)
		fatalf("%v", err)
	}

	corpusPath := resolvePath(repoRoot, corpusFlag)
	corpus, err := loadJSONFile[corpusManifest](corpusPath)
	if err != nil {
		fatalf("load corpus manifest: %v", err)
	}
	queryPath := resolvePath(repoRoot, queryFlag)
	queries, queryErr := loadJSONFile[queryManifest](queryPath)
	if queryErr != nil && strings.TrimSpace(queryFlag) != "" {
		fatalf("load query manifest: %v", queryErr)
	}
	if err := validateQueryManifest(queries); err != nil {
		fatalf("validate query manifest: %v", err)
	}
	editPath := resolvePath(repoRoot, editFlag)
	edits, editErr := loadJSONFile[editManifest](editPath)
	if editErr != nil && strings.TrimSpace(editFlag) != "" {
		fatalf("load edit manifest: %v", editErr)
	}

	selected := map[string]struct{}{}
	for _, lang := range langs {
		selected[lang] = struct{}{}
	}
	samples, err := collectSamples(repoRoot, corpus, selected, langs)
	if err != nil {
		commonEarly := commonRowFields(repoRoot)
		diagLangs := requiredParityLangs
		if len(diagLangs) == 0 {
			diagLangs = langs
		}
		var diagRows []reportRow
		for _, lang := range diagLangs {
			diagRows = append(diagRows, errorRow(commonEarly, sample{Language: lang, Set: "required_coverage", RelPath: "<unavailable corpus>"}, "collect_corpus", countFlag, err))
		}
		writeDiagnosticOutputs(outDir, diagRows, langs)
		fatalf("collect corpus: %v", err)
	}
	if len(samples) == 0 {
		commonEarly := commonRowFields(repoRoot)
		zeroErr := fmt.Errorf("zero corpus samples for languages %s", strings.Join(langs, ","))
		var diagRows []reportRow
		for _, lang := range langs {
			diagRows = append(diagRows, errorRow(commonEarly, sample{Language: lang, Set: "required_coverage", RelPath: "<empty corpus>"}, "collect_corpus", countFlag, zeroErr))
		}
		writeDiagnosticOutputs(outDir, diagRows, langs)
		fatalf("%v", zeroErr)
	}
	coverage := newParityCoverage(requiredParityLangs, samples)

	entries := registryEntries()
	runners := make(map[string]*runner)
	defer func() {
		for _, r := range runners {
			r.close()
		}
	}()
	queryByLang := queries.byLanguage()
	editByLang := edits.byLanguage()

	{
		resolved, rerr := resolveTimingBool(phaseTiming, "GOT_PARSE_PHASE_TIMING")
		if rerr != nil {
			fatalf("%v", rerr)
		}
		phaseTiming = resolved
		if err := validateTimingEnvAdmission(reduceTiming, actionTiming); err != nil {
			fatalf("%v", err)
		}
	}
	resolvedPhaseTiming = phaseTiming
	if phaseTiming {
		if err := os.Setenv("GOT_PARSE_PHASE_TIMING", "1"); err != nil {
			fatalf("enable phase timing: %v", err)
		}
	} else {
		_ = os.Unsetenv("GOT_PARSE_PHASE_TIMING")
	}

	common := commonRowFields(repoRoot)
	resultsPath := filepath.Join(outDir, "results.jsonl")
	resultsFile, err := os.Create(resultsPath)
	if err != nil {
		fatalf("create results: %v", err)
	}
	defer resultsFile.Close()
	writer := bufio.NewWriter(resultsFile)
	enc := json.NewEncoder(writer)
	enc.SetEscapeHTML(false)

	var rows []reportRow
	parityFailures := 0
	requiredParityFailures := 0
	modeFailures := 0
	unsupportedSamples := 0
	editNotApplicableSamples := 0
	editTracker := newEditModeTracker(langs, modes)

	for _, s := range samples {
		r, err := runnerForLanguage(s.Language, entries, runners, hotShapeLimit)
		if err != nil {
			unsupportedSamples++
			coverage.recordSetupFailure(s.Language, err)
			if _, ok := requiredParity[s.Language]; ok {
				requiredParityFailures++
			}
			row := errorRow(common, s, "setup", countFlag, err)
			rows = append(rows, row)
			if err := enc.Encode(row); err != nil {
				fatalf("write results: %v", err)
			}
			continue
		}
		parity := computeParity(r, s.Source, queryByLang[s.Language], parseOnlyGate)
		coverage.recordParity(s.Language, parity)
		if gateOnly {
			if parity.Error != "" {
				parityFailures++
				if _, ok := requiredParity[s.Language]; ok {
					requiredParityFailures++
				}
			}
			row := gateRow(common, s, countFlag, parity)
			rows = append(rows, row)
			if err := enc.Encode(row); err != nil {
				fatalf("write results: %v", err)
			}
			continue
		}
		if parity.Error != "" {
			parityFailures++
			if _, ok := requiredParity[s.Language]; ok {
				requiredParityFailures++
			}
			row := gateRow(common, s, countFlag, parity)
			rows = append(rows, row)
			if err := enc.Encode(row); err != nil {
				fatalf("write results: %v", err)
			}
			if !timeParityFails {
				continue
			}
		}
		modeResult := runModesForSample(common, r, s, parity, modes, countFlag, queryByLang[s.Language], editByLang[s.Language], editTracker)
		modeFailures += modeResult.modeFailures
		editNotApplicableSamples += modeResult.editNotApplicable
		for _, row := range modeResult.rows {
			rows = append(rows, row)
			if err := enc.Encode(row); err != nil {
				fatalf("write results: %v", err)
			}
		}
	}
	if err := writer.Flush(); err != nil {
		fatalf("flush results: %v", err)
	}
	if err := resultsFile.Close(); err != nil {
		fatalf("close results: %v", err)
	}

	meta := metadata{
		Schema:              "parse-gap-metadata-v1",
		Repo:                common.Repo,
		Commit:              common.Commit,
		Branch:              common.Branch,
		Dirty:               gitOutput(repoRoot, "status", "--short"),
		GoVersion:           runtime.Version(),
		DockerImage:         common.DockerImage,
		CPULimit:            common.CPULimit,
		MemoryLimit:         common.MemoryLimit,
		Modes:               modes,
		Languages:           langs,
		Count:               countFlag,
		GateOnly:            gateOnly,
		ArenaBreakdown:      arenaBreakdown,
		HotShapeLimit:       hotShapeLimit,
		EquivCounters:       equivCounters,
		RuntimeAudit:        runtimeAudit,
		ReduceTiming:        reduceTiming,
		ActionTiming:        actionTiming,
		CorpusManifest:      relOrAbs(repoRoot, corpusPath),
		CorpusManifestSHA:   sha256File(corpusPath),
		QueryManifest:       relOrAbs(repoRoot, queryPath),
		QueryManifestSHA:    sha256File(queryPath),
		EditManifest:        relOrAbs(repoRoot, editPath),
		EditManifestSHA:     sha256File(editPath),
		Environment:         captureEnvironment(),
		GeneratedAtUTC:      time.Now().UTC().Format(time.RFC3339),
		TotalSamples:        len(samples),
		TotalRows:           len(rows),
		ParityFailures:      parityFailures,
		RequiredParityLangs: requiredParityLangs,
		RequiredParityFails: requiredParityFailures,
		ModeFailures:        modeFailures,
		UnsupportedSamples:  unsupportedSamples,
		EditNotApplicable:   editNotApplicableSamples,
		ParseOnlyGate:       parseOnlyGate,
		PhaseTiming:         phaseTiming,
		ParityCoverage:      coverage.snapshot(),
	}
	if err := writeJSON(filepath.Join(outDir, "metadata.json"), meta); err != nil {
		fatalf("write metadata: %v", err)
	}
	summary := renderSummary(rows, langs)
	if err := os.WriteFile(filepath.Join(outDir, "summary.md"), []byte(summary), 0o644); err != nil {
		fatalf("write summary: %v", err)
	}
	fmt.Print(summary)
	fmt.Printf("\nresults: %s\n", resultsPath)

	if covErr := coverage.validate(gateOnly); covErr != nil {
		fatalf("required parity coverage: %v", covErr)
	}
	if !gateOnly {
		if err := editTracker.validate(); err != nil {
			fatalf("%v", err)
		}
	}
	if requiredParityFailures > 0 {
		fatalf("%d required parity failure(s) for language(s): %s", requiredParityFailures, strings.Join(requiredParityLangs, ","))
	}
	if parityFailures > 0 && !allowParityFail {
		fatalf("%d parity failure(s); rerun with --allow-parity-fail to keep exit zero", parityFailures)
	}
	if modeFailures > 0 {
		fatalf("%d mode failure(s)", modeFailures)
	}
}

type commonFields struct {
	Repo        string
	Commit      string
	Branch      string
	GoVersion   string
	DockerImage string
	CPULimit    string
	MemoryLimit string
	RunID       string
}

func commonRowFields(repoRoot string) commonFields {
	return commonFields{
		Repo:        "odvcencio/gotreesitter",
		Commit:      gitOutput(repoRoot, "rev-parse", "HEAD"),
		Branch:      gitOutput(repoRoot, "rev-parse", "--abbrev-ref", "HEAD"),
		GoVersion:   runtime.Version(),
		DockerImage: getenvDefault("GTS_PARSE_GAP_DOCKER_IMAGE", ""),
		CPULimit:    firstNonEmpty(os.Getenv("GTS_PARSE_GAP_CPUS"), os.Getenv("CPUS")),
		MemoryLimit: firstNonEmpty(os.Getenv("GTS_PARSE_GAP_MEMORY"), os.Getenv("MEMORY")),
		RunID:       fmt.Sprintf("%s-%d", time.Now().UTC().Format("20060102T150405Z"), os.Getpid()),
	}
}

func registryEntries() map[string]grammars.LangEntry {
	entries := make(map[string]grammars.LangEntry)
	for _, entry := range grammars.AllLanguages() {
		entries[entry.Name] = entry
	}
	return entries
}

func runnerForLanguage(name string, entries map[string]grammars.LangEntry, cache map[string]*runner, hotShapeLimit int) (*runner, error) {
	if r := cache[name]; r != nil {
		r.setHotShapeLimit(hotShapeLimit)
		return r, nil
	}
	entry, ok := entries[name]
	if !ok {
		return nil, fmt.Errorf("language %q is not in grammars registry", name)
	}
	report, ok := grammars.ParseSupportFor(name)
	if !ok || report.Backend == grammars.ParseBackendUnsupported {
		return nil, fmt.Errorf("language %q parse backend is unsupported", name)
	}
	goLang := entry.Language()
	cLang, err := cgoharness.ParityCLanguage(name)
	if err != nil {
		return nil, fmt.Errorf("load C oracle language: %w", err)
	}
	cParser := sitter.NewParser()
	if err := cParser.SetLanguage(cLang); err != nil {
		cParser.Close()
		return nil, fmt.Errorf("set C language: %w", err)
	}
	r := &runner{
		name:        name,
		entry:       entry,
		support:     report,
		goLang:      goLang,
		goParser:    gotreesitter.NewParser(goLang),
		cLang:       cLang,
		c:           cParser,
		phaseTiming: resolvedPhaseTiming,
	}
	r.setHotShapeLimit(hotShapeLimit)
	cache[name] = r
	return r, nil
}

func (r *runner) setHotShapeLimit(limit int) {
	if r == nil {
		return
	}
	r.hotShapeLimit = limit
	if limit <= 0 {
		r.profile = nil
		diag.SetParserAmbiguityProfile(r.goParser, nil)
		return
	}
	if r.profile == nil {
		r.profile = diag.NewAmbiguityProfile()
	}
	diag.SetParserAmbiguityProfile(r.goParser, r.profile)
}

func (r *runner) resetMeasurementDiagnostics() {
	if r != nil && r.profile != nil {
		r.profile.Reset()
	}
}

func (r *runner) close() {
	if r != nil && r.c != nil {
		r.c.Close()
	}
}

// goCleanMatchesCRoot reports whether a Go tree is clean for the corpus
// split in this report: it satisfies the shared full-span clean predicate
// and its root starts at the same byte as the C root. Pinned C starts its
// root after the padding its lexer skipped (C/tree.c:55-56: the root node
// uses ts_subtree_padding), so equal starts require the Go and C roots to
// skip the same leading padding.
func goCleanMatchesCRoot(goTree *gotreesitter.Tree, source []byte, cRoot *sitter.Node) bool {
	if goTree == nil || goTree.RootNode() == nil || cRoot == nil {
		return false
	}
	return cgoharness.IsAcceptedFullSpanCleanGoTree(goTree, source) &&
		goTree.RootNode().StartByte() == uint32(cRoot.StartByte())
}

func computeParity(r *runner, source []byte, queries []querySpec, parseOnlyGate bool) paritySummary {
	cTree := r.c.Parse(source, nil)
	if cTree == nil || cTree.RootNode() == nil {
		return paritySummary{Error: "c_parse: C parser returned nil tree"}
	}
	defer cTree.Close()

	goTree, err := parseGo(r, source)
	if err != nil {
		return paritySummary{Error: "go_parse: " + err.Error()}
	}
	if goTree == nil || goTree.RootNode() == nil {
		return paritySummary{Error: "go_parse: gotreesitter returned nil tree"}
	}
	defer goTree.Release()

	cRoot := cTree.RootNode()
	goRoot := goTree.RootNode()
	noError := !cRoot.HasError() && !goRoot.HasError()
	diff := cgoharness.FirstDivergenceDumpV1(goRoot, r.goLang, cRoot)
	deep := diff == nil
	goHasError := goRoot.HasError()
	goStoppedEarly := goTree.ParseStoppedEarly()
	goClean := goCleanMatchesCRoot(goTree, source, cRoot)
	summary := paritySummary{
		NoError:        noError,
		SExpr:          deep,
		Deep:           deep,
		Compared:       true,
		GoHasError:     goHasError,
		GoStoppedEarly: goStoppedEarly,
		Clean:          goClean,
	}
	if !noError {
		if goRoot.HasError() != cRoot.HasError() {
			summary.Error = fmt.Sprintf("root_error: go=%v c=%v", goRoot.HasError(), cRoot.HasError())
		}
	}
	if diff != nil {
		summary.Error = fmt.Sprintf("deep_%s at %s: go=%s c=%s", diff.Category, diff.Path, diff.GoValue, diff.CValue)
	}
	if summary.Error != "" {
		return summary
	}
	if parseOnlyGate {
		return summary
	}
	if strings.TrimSpace(r.entry.HighlightQuery) != "" {
		ok, detail, err := highlightParity(r, goTree, cTree, source, r.entry.HighlightQuery)
		summary.Highlight = &ok
		if err != nil {
			summary.Error = "highlight: " + err.Error()
		} else if !ok {
			summary.Error = "highlight: " + detail
		}
	}
	if len(queries) > 0 {
		if err := validateDeclaredQueries(queries); err != nil {
			ok := false
			summary.Query = &ok
			if summary.Error != "" {
				summary.Error += "; " + err.Error()
			} else {
				summary.Error = err.Error()
			}
			return summary
		}
		ok := true
		var failures []string
		for _, q := range queries {
			qok, err := queryParity(r, goTree, cTree, source, q.Query)
			if err != nil {
				failures = append(failures, fmt.Sprintf("query %q: %v", q.Name, err))
				continue
			}
			if !qok {
				failures = append(failures, fmt.Sprintf("query %q: capture mismatch", q.Name))
			}
		}
		if len(failures) > 0 {
			ok = false
			msg := strings.Join(failures, "; ")
			if summary.Error != "" {
				summary.Error += "; " + msg
			} else {
				summary.Error = msg
			}
		}
		summary.Query = &ok
	}
	return summary
}

func parseGo(r *runner, source []byte) (*gotreesitter.Tree, error) {
	switch r.support.Backend {
	case grammars.ParseBackendTokenSource:
		if r.entry.TokenSourceFactory == nil {
			return nil, fmt.Errorf("token_source backend without factory")
		}
		return r.goParser.ParseWithTokenSource(source, r.entry.TokenSourceFactory(source, r.goLang))
	case grammars.ParseBackendDFA, grammars.ParseBackendDFAPartial:
		return r.goParser.Parse(source)
	default:
		return nil, fmt.Errorf("unsupported backend %q", r.support.Backend)
	}
}

func parseGoIncremental(r *runner, source []byte, oldTree *gotreesitter.Tree) (*gotreesitter.Tree, gotreesitter.IncrementalParseProfile, bool, error) {
	switch r.support.Backend {
	case grammars.ParseBackendTokenSource:
		if r.entry.TokenSourceFactory == nil {
			return nil, gotreesitter.IncrementalParseProfile{}, false, fmt.Errorf("token_source backend without factory")
		}
		tree, profile, err := r.goParser.ParseIncrementalWithTokenSourceProfiled(source, oldTree, r.entry.TokenSourceFactory(source, r.goLang))
		return tree, profile, true, err
	case grammars.ParseBackendDFA, grammars.ParseBackendDFAPartial:
		tree, profile, err := r.goParser.ParseIncrementalProfiled(source, oldTree)
		return tree, profile, true, err
	default:
		return nil, gotreesitter.IncrementalParseProfile{}, false, fmt.Errorf("unsupported backend %q", r.support.Backend)
	}
}

type editModeTracker struct {
	requested     map[string]bool
	reached       map[string]bool
	applicable    map[string]int
	notApplicable int
}

func newEditModeTracker(langs, modes []string) *editModeTracker {
	tracker := &editModeTracker{requested: map[string]bool{}, reached: map[string]bool{}, applicable: map[string]int{}}
	for _, mode := range modes {
		if mode != "go_edit" {
			continue
		}
		for _, lang := range langs {
			tracker.requested[lang] = true
		}
	}
	return tracker
}

// noteReachedModeLoop records that a sample for lang reached the go_edit
// mode loop. Only reached languages are subject to validate below:
// samples that fail setup or parity never reach the loop, and those
// causes are reported by the coverage/parity rules, not here.
func (t *editModeTracker) noteReachedModeLoop(lang string) {
	if t == nil {
		return
	}
	if t.reached == nil {
		t.reached = map[string]bool{}
	}
	t.reached[lang] = true
}

func (t *editModeTracker) validate() error {
	if t == nil {
		return nil
	}
	var missing []string
	for lang := range t.requested {
		if t.reached[lang] && t.applicable[lang] == 0 {
			missing = append(missing, lang)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	sort.Strings(missing)
	return fmt.Errorf("go_edit requested for language(s) %s but no sample had an applicable edit target", strings.Join(missing, ","))
}

type modeLoopResult struct {
	rows              []reportRow
	modeFailures      int
	editNotApplicable int
}

func runModesForSample(common commonFields, r *runner, s sample, parity paritySummary, modes []string, count int, queries []querySpec, edits []editSpec, tracker *editModeTracker) modeLoopResult {
	var result modeLoopResult
	for _, mode := range modes {
		if mode == "go_edit" && tracker != nil {
			tracker.noteReachedModeLoop(s.Language)
		}
		measurement := measureMode(r, mode, s.Source, count, queries, edits)
		row := buildRow(common, s, mode, count, parity, measurement)
		// A missing function body with no parity error is
		// edit_not_applicable, even when the Go tree has errors or
		// stopped early (e.g. an error tree matching C). With a
		// parity error it is parity_blocked (the name classify()
		// gives a parity.Error): that failure is already counted
		// elsewhere and governed by --allow-parity-fail, so it adds
		// neither to modeFailures nor to tracker.applicable.
		if mode == "go_edit" && errors.Is(measurement.err, errEditTargetAbsent) {
			if parity.Error != "" {
				row.Blocker = "parity_blocked"
			} else {
				row.Blocker = "edit_not_applicable"
				result.editNotApplicable++
				if tracker != nil {
					tracker.notApplicable++
				}
			}
		} else {
			row.Blocker = classify(row)
			if measurement.err != nil {
				result.modeFailures++
			}
			if mode == "go_edit" && tracker != nil {
				tracker.applicable[s.Language]++
			}
		}
		result.rows = append(result.rows, row)
	}
	return result
}

func measureMode(r *runner, mode string, source []byte, count int, queries []querySpec, edits []editSpec) runMeasurement {
	var resolved *resolvedEdit
	if mode == "go_edit" {
		res, err := resolveEdit(r, source, edits)
		if err != nil {
			return runMeasurement{err: err}
		}
		if err := validateResolvedEdit(r, source, res); err != nil {
			return runMeasurement{err: err}
		}
		resolved = &res
	}
	editMode := mode == "go_edit" || mode == "go_noop_incremental"
	runtime.GC()
	var before, after runtime.MemStats
	if !editMode {
		runtime.ReadMemStats(&before)
	}
	var last runtimeStats
	durations := make([]int64, 0, count)
	var editBytes, editAllocs uint64
	for i := 0; i < count; i++ {
		r.resetMeasurementDiagnostics()
		if editMode {
			prep, err := prepareEditIteration(r, source)
			if err != nil {
				return runMeasurement{durations: durations, bytes: editBytes, allocs: editAllocs, runtime: last, err: err}
			}
			// The setup parse is untimed; do not attribute its hot shapes to this row.
			r.resetMeasurementDiagnostics()
			var iterBefore, iterAfter runtime.MemStats
			runtime.ReadMemStats(&iterBefore)
			start := time.Now()
			stats, err := executeEditIteration(r, prep, source, resolved, mode == "go_noop_incremental")
			elapsed := time.Since(start).Nanoseconds()
			runtime.ReadMemStats(&iterAfter)
			editBytes += iterAfter.TotalAlloc - iterBefore.TotalAlloc
			editAllocs += iterAfter.Mallocs - iterBefore.Mallocs
			if err != nil {
				return runMeasurement{durations: durations, bytes: editBytes, allocs: editAllocs, runtime: last, err: err}
			}
			durations = append(durations, elapsed)
			last = stats
			continue
		}
		start := time.Now()
		stats, err := runModeOnce(r, mode, source, queries, edits)
		elapsed := time.Since(start).Nanoseconds()
		if err != nil {
			runtime.ReadMemStats(&after)
			return runMeasurement{
				durations: durations,
				bytes:     after.TotalAlloc - before.TotalAlloc,
				allocs:    after.Mallocs - before.Mallocs,
				runtime:   last,
				err:       err,
			}
		}
		durations = append(durations, elapsed)
		last = stats
	}
	if editMode {
		return runMeasurement{durations: durations, bytes: editBytes, allocs: editAllocs, runtime: last}
	}
	runtime.ReadMemStats(&after)
	return runMeasurement{
		durations: durations,
		bytes:     after.TotalAlloc - before.TotalAlloc,
		allocs:    after.Mallocs - before.Mallocs,
		runtime:   last,
	}
}

func runModeOnce(r *runner, mode string, source []byte, queries []querySpec, edits []editSpec) (runtimeStats, error) {
	switch mode {
	case "cgo_full":
		tree := r.c.Parse(source, nil)
		if tree == nil || tree.RootNode() == nil {
			return runtimeStats{}, fmt.Errorf("C parser returned nil tree")
		}
		tree.Close()
		return runtimeStats{}, nil
	case "go_full":
		tree, err := parseGo(r, source)
		return statsFromGoTree(r, tree, 0, 0), releaseTree(tree, err)
	case "go_no_tree", "go_no_compat":
		return runtimeStats{}, fmt.Errorf("mode %q is unavailable: it has no distinct implementation; supported modes: %s", mode, strings.Join(supportedModes, ","))
	case "go_parse_query":
		if len(queries) == 0 {
			return runtimeStats{}, fmt.Errorf("no query manifest entry for %s", r.name)
		}
		if err := validateDeclaredQueries(queries); err != nil {
			return runtimeStats{}, err
		}
		tree, err := parseGo(r, source)
		if err != nil {
			releaseTree(tree, nil)
			return runtimeStats{}, err
		}
		var totalCaptures uint64
		var agg queryTimingStats
		for _, q := range queries {
			captures, qTiming, qErr := runGoQuery(r, tree, source, q.Query)
			if qErr != nil {
				stats := statsFromGoTree(r, tree, totalCaptures, 0, agg)
				return stats, releaseTree(tree, fmt.Errorf("query %q: %w", q.Name, qErr))
			}
			totalCaptures += captures
			agg.compileNS += qTiming.compileNS
			agg.execNS += qTiming.execNS
			agg.rootNS += qTiming.rootNS
			agg.cursorNS += qTiming.cursorNS
		}
		stats := statsFromGoTree(r, tree, totalCaptures, 0, agg)
		stats.QueryCount = len(queries)
		stats.QueryNames = queryNames(queries)
		return stats, releaseTree(tree, nil)
	case "go_cursor_walk":
		tree, err := parseGo(r, source)
		if err != nil {
			return statsFromGoTree(r, tree, 0, 0), releaseTree(tree, err)
		}
		nodes := walkCursor(tree)
		stats := statsFromGoTree(r, tree, 0, nodes)
		return stats, releaseTree(tree, nil)
	case "go_sexpr":
		tree, err := parseGo(r, source)
		if err != nil {
			return statsFromGoTree(r, tree, 0, 0), releaseTree(tree, err)
		}
		_ = tree.RootNode().SExpr(r.goLang)
		return statsFromGoTree(r, tree, 0, 0), releaseTree(tree, nil)
	case "go_parent_sibling":
		tree, err := parseGo(r, source)
		if err != nil {
			return statsFromGoTree(r, tree, 0, 0), releaseTree(tree, err)
		}
		touchParentSibling(tree.RootNode())
		return statsFromGoTree(r, tree, 0, 0), releaseTree(tree, nil)
	case "go_edit":
		stats, err := runGoEdit(r, source, edits, false)
		return stats, err
	case "go_noop_incremental":
		stats, err := runGoEdit(r, source, edits, true)
		return stats, err
	default:
		return runtimeStats{}, fmt.Errorf("unsupported mode %q", mode)
	}
}

func releaseTree(tree *gotreesitter.Tree, err error) error {
	if tree != nil {
		tree.Release()
	}
	return err
}

type queryTimingStats struct {
	compileNS int64
	execNS    int64
	rootNS    int64
	cursorNS  int64
}

func statsFromGoTree(r *runner, tree *gotreesitter.Tree, queryCaptures, cursorNodes uint64, queryTiming ...queryTimingStats) runtimeStats {
	if tree == nil {
		return runtimeStats{}
	}
	rt := tree.ParseRuntime()
	stats := statsFromRuntime(rt)
	stats.QueryCaptures = queryCaptures
	if len(queryTiming) > 0 {
		stats.QueryCompileNS = queryTiming[0].compileNS
		stats.QueryExecNS = queryTiming[0].execNS
		stats.QueryRootNS = queryTiming[0].rootNS
		stats.QueryCursorNS = queryTiming[0].cursorNS
	}
	stats.CursorNodes = cursorNodes
	if r != nil && r.profile != nil && r.hotShapeLimit > 0 {
		chainTotals := r.profile.SnapshotReduceChainTotals()
		stats.ReduceChainClassHits = chainTotals.ReduceChainClassHits
		stats.ReduceChainStopNoAction = chainTotals.ReduceChainStopNoAction
		stats.ReduceChainStopMulti = chainTotals.ReduceChainStopMulti
		stats.ReduceChainStopShift = chainTotals.ReduceChainStopShift
		stats.ReduceChainStopAccept = chainTotals.ReduceChainStopAccept
		stats.ReduceChainStopDead = chainTotals.ReduceChainStopDead
		stats.ReduceChainStopCycle = chainTotals.ReduceChainStopCycle
		stats.ReduceChainStopLimit = chainTotals.ReduceChainStopLimit
		stats.HotAmbiguities = hotGLRStatesFromProfile(r.goLang, r.profile.SnapshotTop(r.hotShapeLimit))
		stats.HotReduceChains = hotGLRStatesFromProfile(r.goLang, r.profile.SnapshotTopReduceChains(r.hotShapeLimit))
		stats.HotReduceChainRuns = hotGLRStatesFromProfile(r.goLang, r.profile.SnapshotTopReduceChainRuns(r.hotShapeLimit))
		stats.HotMergeStates = hotGLRStatesFromProfile(r.goLang, r.profile.SnapshotTopMergeStates(r.hotShapeLimit))
	}
	return stats
}

func hotGLRStatesFromProfile(lang *gotreesitter.Language, stats []diag.AmbiguityStat) []hotGLRState {
	if len(stats) == 0 {
		return nil
	}
	out := make([]hotGLRState, 0, len(stats))
	for _, stat := range stats {
		row := hotGLRState{
			State:                          stat.State,
			Lookahead:                      stat.Lookahead,
			LookaheadName:                  symbolName(lang, gotreesitter.Symbol(stat.Lookahead)),
			ActionCount:                    stat.ActionCount,
			ShiftCount:                     stat.ShiftCount,
			ReduceCount:                    stat.ReduceCount,
			ReduceSymbol:                   stat.ReduceSymbol,
			ChildCount:                     stat.ChildCount,
			ProductionID:                   stat.ProductionID,
			Hits:                           stat.Hits,
			Forks:                          stat.Forks,
			MultiStackHits:                 stat.MultiStackHits,
			StackInTotal:                   stat.StackInTotal,
			StackInMax:                     stat.StackInMax,
			ReduceChainHits:                stat.ReduceChainHits,
			ReduceChainSteps:               stat.ReduceChainSteps,
			ReduceChainMaxLen:              stat.ReduceChainMaxLen,
			ReduceChainNS:                  stat.ReduceChainNanos,
			ReduceChainRuns:                stat.ReduceChainRuns,
			ReduceChainClassHits:           stat.ReduceChainClassHits,
			ReduceChainStopNoAction:        stat.ReduceChainStopNoAction,
			ReduceChainStopMulti:           stat.ReduceChainStopMulti,
			ReduceChainStopShift:           stat.ReduceChainStopShift,
			ReduceChainStopAccept:          stat.ReduceChainStopAccept,
			ReduceChainStopDead:            stat.ReduceChainStopDead,
			ReduceChainStopCycle:           stat.ReduceChainStopCycle,
			ReduceChainStopLimit:           stat.ReduceChainStopLimit,
			ReduceChainTerminalState:       stat.ReduceChainTerminalState,
			ReduceChainTerminalActionClass: stat.ReduceChainTerminalActionClass,
			ReduceChainTerminalActionName:  classifiedActionClassName(stat.ReduceChainTerminalActionClass),
			ActionNS:                       stat.ActionNanos,
			ExtraShiftNS:                   stat.ExtraShiftNanos,
			NoActionNS:                     stat.NoActionNanos,
			ConflictChoiceNS:               stat.ConflictChoiceNanos,
			ConflictForkNS:                 stat.ConflictForkNanos,
			SingleShiftNS:                  stat.SingleShiftNanos,
			SingleReduceNS:                 stat.SingleReduceNanos,
			SingleAcceptNS:                 stat.SingleAcceptNanos,
			SingleRecoverNS:                stat.SingleRecoverNanos,
			SingleOtherNS:                  stat.SingleOtherNanos,
			MergeCalls:                     stat.MergeCalls,
			MergeStacksIn:                  stat.MergeStacksIn,
			MergeStacksOut:                 stat.MergeStacksOut,
			MergeStacksInMax:               stat.MergeStacksInMax,
			MergeStacksOutMax:              stat.MergeStacksOutMax,
		}
		if stat.ReduceSymbol != 0 || stat.ChildCount != 0 || stat.ProductionID != 0 {
			row.ReduceSymbolName = symbolName(lang, gotreesitter.Symbol(stat.ReduceSymbol))
		}
		if len(stat.Actions) > 0 {
			row.Actions = make([]hotGLRAction, 0, len(stat.Actions))
			for _, action := range stat.Actions {
				row.Actions = append(row.Actions, hotGLRAction{
					Type:              action.Type,
					TypeName:          parseActionTypeName(gotreesitter.ParseActionType(action.Type)),
					State:             action.State,
					Symbol:            uint16(action.Symbol),
					SymbolName:        symbolName(lang, gotreesitter.Symbol(action.Symbol)),
					ChildCount:        action.ChildCount,
					DynamicPrecedence: action.DynamicPrecedence,
					ProductionID:      action.ProductionID,
					Extra:             action.Extra,
					Repetition:        action.Repetition,
				})
			}
		}
		out = append(out, row)
	}
	return out
}

func symbolName(lang *gotreesitter.Language, sym gotreesitter.Symbol) string {
	if lang == nil {
		return ""
	}
	idx := int(sym)
	if idx < 0 || idx >= len(lang.SymbolNames) {
		return ""
	}
	return lang.SymbolNames[idx]
}

func parseActionTypeName(t gotreesitter.ParseActionType) string {
	switch t {
	case gotreesitter.ParseActionShift:
		return "shift"
	case gotreesitter.ParseActionReduce:
		return "reduce"
	case gotreesitter.ParseActionAccept:
		return "accept"
	case gotreesitter.ParseActionRecover:
		return "recover"
	default:
		return fmt.Sprintf("action_%d", t)
	}
}

func classifiedActionClassName(class uint8) string {
	switch class {
	case 0:
		return "no_action"
	case 1:
		return "single_reduce"
	case 2:
		return "single_shift"
	case 3:
		return "single_accept"
	case 4:
		return "single_other"
	case 5:
		return "multi"
	default:
		return fmt.Sprintf("class_%d", class)
	}
}

func statsFromRuntime(rt gotreesitter.ParseRuntime) runtimeStats {
	return runtimeStats{
		StopReason:             string(rt.StopReason),
		SourceLen:              rt.SourceLen,
		ExpectedEOFByte:        rt.ExpectedEOFByte,
		RootEndByte:            rt.RootEndByte,
		Truncated:              rt.Truncated,
		TokenSourceEOFEarly:    rt.TokenSourceEOFEarly,
		LastTokenEndByte:       rt.LastTokenEndByte,
		LastTokenSymbol:        uint16(rt.LastTokenSymbol),
		LastTokenWasEOF:        rt.LastTokenWasEOF,
		IterationLimit:         rt.IterationLimit,
		NodeLimit:              rt.NodeLimit,
		MemoryBudgetBytes:      rt.MemoryBudgetBytes,
		MemoryBudgetStopSource: rt.MemoryBudgetStopSource,
		RuntimeHeapGrowthB:     rt.RuntimeHeapGrowthBytes,
		RuntimeSysGrowthB:      rt.RuntimeSysGrowthBytes,
		Tokens:                 rt.TokensConsumed,
		Iterations:             rt.Iterations,
		NodesAllocated:         rt.NodesAllocated,
		MaxStacksSeen:          rt.MaxStacksSeen,
		SingleStackTokens:      rt.SingleStackTokens,
		MultiStackTokens:       rt.MultiStackTokens,
		ArenaCapacityB:         rt.ArenaBytesAllocated,
	}
}

func runGoEdit(r *runner, source []byte, edits []editSpec, noop bool) (runtimeStats, error) {
	if noop {
		prep, err := prepareEditIteration(r, source)
		if err != nil {
			return runtimeStats{}, err
		}
		r.resetMeasurementDiagnostics()
		return executeEditIteration(r, prep, source, nil, true)
	}
	resolved, err := resolveEdit(r, source, edits)
	if err != nil {
		return runtimeStats{}, err
	}
	if err := validateResolvedEdit(r, source, resolved); err != nil {
		return runtimeStats{}, err
	}
	prep, err := prepareEditIteration(r, source)
	if err != nil {
		return runtimeStats{}, err
	}
	r.resetMeasurementDiagnostics()
	return executeEditIteration(r, prep, source, &resolved, false)
}

type resolvedEdit struct {
	FixtureName  string
	Selector     string
	Kind         string
	Replacement  string
	Start        int
	OldEnd       int
	NewEnd       int
	BodyStart    int
	BodyEnd      int
	EditedSource []byte
	OriginalSHA  string
	EditedSHA    string
	Candidate    editCandidate
	InputEdit    gotreesitter.InputEdit
}

type preparedEditIteration struct {
	oldTree *gotreesitter.Tree
	setupNS int64
}

func prepareEditIteration(r *runner, source []byte) (preparedEditIteration, error) {
	notifyEditStage("prepare")
	setupStart := time.Now()
	oldTree, err := parseGo(r, source)
	setupNS := time.Since(setupStart).Nanoseconds()
	if err != nil {
		return preparedEditIteration{}, err
	}
	return preparedEditIteration{oldTree: oldTree, setupNS: setupNS}, nil
}

// executeEditIteration takes ownership of prep.oldTree and releases it.
func executeEditIteration(r *runner, prep preparedEditIteration, source []byte, resolved *resolvedEdit, noop bool) (runtimeStats, error) {
	notifyEditStage("execute")
	if prep.oldTree != nil {
		defer prep.oldTree.Release()
	}
	edited := source
	var editNS int64
	if !noop {
		if resolved == nil {
			return runtimeStats{}, fmt.Errorf("go_edit: resolved edit fixture is unavailable")
		}
		if err := rejectZeroInputEdit(resolved.InputEdit); err != nil {
			return runtimeStats{}, err
		}
		edited = resolved.EditedSource
		editStart := time.Now()
		prep.oldTree.Edit(resolved.InputEdit)
		editNS = time.Since(editStart).Nanoseconds()
	}
	tree, profile, ok, err := parseGoIncremental(r, edited, prep.oldTree)
	if err != nil {
		return runtimeStats{}, err
	}
	defer tree.Release()
	stats := statsFromGoTree(r, tree, 0, 0)
	if ok {
		stats.ParseWallNS = profile.ReparseNanos + profile.ReuseCursorNanos
		stats.SetupParseNS = prep.setupNS
		stats.TreeEditNS = editNS
		stats.IncrementalReuseNS = profile.ReuseCursorNanos
		stats.IncrementalReparseNS = profile.ReparseNanos
		stats.NodesAllocated = int(profile.NewNodesAllocated)
		stats.Tokens = profile.TokensConsumed
	}
	if noop && (tree == prep.oldTree || (ok && profile.TokensConsumed == 0 && profile.NewNodesAllocated == 0)) {
		// The no-edit shortcut returns the retained setup tree; its
		// ParseRuntime describes the setup parse, not this row's work.
		stats.Iterations = 0
		stats.MaxStacksSeen = 0
		stats.SingleStackTokens = 0
		stats.MultiStackTokens = 0
		stats.StopReason = ""
		stats.Tokens = 0
		stats.NodesAllocated = 0
		stats.ArenaCapacityB = 0
	}
	if !noop && resolved != nil {
		stats.EditFixture = resolved.FixtureName
		stats.EditSelector = resolved.Selector
		stats.EditKind = resolved.Kind
		stats.EditReplacement = resolved.Replacement
		stats.EditStartByte = resolved.Start
		stats.EditOldEndByte = resolved.OldEnd
		stats.EditNewEndByte = resolved.NewEnd
		stats.EditOriginalSHA256 = resolved.OriginalSHA
		stats.EditedSHA256 = resolved.EditedSHA
	}
	return stats, nil
}

func resolveEdit(r *runner, source []byte, edits []editSpec) (resolvedEdit, error) {
	langName := ""
	if r != nil {
		langName = r.name
	}
	if len(edits) == 0 {
		return resolvedEdit{}, fmt.Errorf("go_edit: no edit fixture declared for language %q", langName)
	}
	if len(edits) > 1 {
		return resolvedEdit{}, fmt.Errorf("go_edit: ambiguous edit fixtures for language %q: %d entries, want exactly one", langName, len(edits))
	}
	spec := edits[0]
	kind := spec.Edit["kind"]
	text := spec.Edit["text"]
	if kind != "replace_middle_byte" {
		return resolvedEdit{}, fmt.Errorf("go_edit: unsupported edit kind %q for fixture %q", kind, spec.Name)
	}
	if len(text) != 1 {
		return resolvedEdit{}, fmt.Errorf("go_edit: replace_middle_byte requires single-byte replacement text, got %q for fixture %q", text, spec.Name)
	}
	tree, err := parseGo(r, source)
	if err != nil {
		return resolvedEdit{}, err
	}
	defer tree.Release()
	_, body, err := findFirstFunctionBody(tree.RootNode(), r.goLang, spec.Selector)
	if err != nil {
		return resolvedEdit{}, fmt.Errorf("go_edit fixture %q: %w", spec.Name, err)
	}
	bodyStart := int(body.StartByte())
	bodyEnd := int(body.EndByte())
	if bodyStart < 0 || bodyEnd > len(source) || bodyStart >= bodyEnd {
		return resolvedEdit{}, fmt.Errorf("go_edit fixture %q: invalid body interval [%d,%d)", spec.Name, bodyStart, bodyEnd)
	}
	repl := text[0]
	mid := bodyStart + (bodyEnd-bodyStart)/2
	pos := -1
	for d := 0; d < bodyEnd-bodyStart && pos < 0; d++ {
		candidates := [2]int{mid - d, mid + d}
		if d == 0 {
			candidates = [2]int{mid, -1}
		}
		for _, cand := range candidates {
			if cand < bodyStart || cand >= bodyEnd || cand < 0 || cand >= len(source) {
				continue
			}
			if source[cand] != repl {
				pos = cand
				break
			}
		}
	}
	if pos < 0 {
		return resolvedEdit{}, fmt.Errorf("go_edit fixture %q: no byte in body [%d,%d) differs from replacement %q", spec.Name, bodyStart, bodyEnd, text)
	}
	candidate := editCandidate{start: pos, oldEnd: pos + 1, replacement: []byte(text)}
	edited := applyEdit(source, candidate)
	origSum := sha256.Sum256(source)
	editSum := sha256.Sum256(edited)
	return resolvedEdit{
		FixtureName:  spec.Name,
		Selector:     spec.Selector,
		Kind:         kind,
		Replacement:  text,
		Start:        pos,
		OldEnd:       pos + 1,
		NewEnd:       pos + len(text),
		BodyStart:    bodyStart,
		BodyEnd:      bodyEnd,
		EditedSource: edited,
		OriginalSHA:  hex.EncodeToString(origSum[:]),
		EditedSHA:    hex.EncodeToString(editSum[:]),
		Candidate:    candidate,
		InputEdit:    candidate.inputEdit(source, edited),
	}, nil
}

// findFirstFunctionBody returns the first function/method node (in
// document order) matching selector together with its body child. The
// body is the node's "body" field when present, otherwise a child whose
// type names a block. Function selectors match function_declaration /
// function_definition / function_item; method selectors match
// method_declaration / method_definition / method_item.
func findFirstFunctionBody(root *gotreesitter.Node, lang *gotreesitter.Language, selector string) (*gotreesitter.Node, *gotreesitter.Node, error) {
	var match map[string]bool
	switch selector {
	case "first_function_body":
		match = map[string]bool{"function_declaration": true, "function_definition": true, "function_item": true}
	case "first_method_body":
		match = map[string]bool{"method_declaration": true, "method_definition": true, "method_item": true}
	default:
		return nil, nil, fmt.Errorf("unsupported edit selector %q (supported: first_function_body, first_method_body)", selector)
	}
	var foundFn, foundBody *gotreesitter.Node
	sawBodyless := false
	var walk func(n *gotreesitter.Node) bool
	walk = func(n *gotreesitter.Node) bool {
		if n == nil {
			return false
		}
		if match[n.Type(lang)] {
			if body := bodyChild(n, lang); body != nil {
				foundFn = n
				foundBody = body
				return true
			}
			sawBodyless = true
		}
		for i := 0; i < n.ChildCount(); i++ {
			if walk(n.Child(i)) {
				return true
			}
		}
		return false
	}
	walk(root)
	if foundFn != nil {
		return foundFn, foundBody, nil
	}
	if sawBodyless {
		return nil, nil, fmt.Errorf("selector %q matched a node without a body: %w", selector, errEditTargetAbsent)
	}
	return nil, nil, fmt.Errorf("selector %q matched no function/method node: %w", selector, errEditTargetAbsent)
}

func bodyChild(n *gotreesitter.Node, lang *gotreesitter.Language) *gotreesitter.Node {
	if body := n.ChildByFieldName("body", lang); body != nil {
		return body
	}
	for i := 0; i < n.ChildCount(); i++ {
		child := n.Child(i)
		switch child.Type(lang) {
		case "block", "block_statement", "statement_block", "compound_statement", "function_body", "suite":
			return child
		}
	}
	return nil
}

// errReuseCertified reports whether the language's certificate carries the
// ErrReuse mode, looked up by grammar blob SHA (as in gradErrReuse).
func errReuseCertified(lang *gotreesitter.Language) bool {
	if lang == nil {
		return false
	}
	sha, ok := lang.GrammarBlobSHA256()
	return ok && certified.Blobs[sha].Modes&certified.ErrReuse != 0
}

func cInputEdit(e gotreesitter.InputEdit) sitter.InputEdit {
	return sitter.InputEdit{
		StartByte: uint(e.StartByte), OldEndByte: uint(e.OldEndByte), NewEndByte: uint(e.NewEndByte),
		StartPosition:  sitter.Point{Row: uint(e.StartPoint.Row), Column: uint(e.StartPoint.Column)},
		OldEndPosition: sitter.Point{Row: uint(e.OldEndPoint.Row), Column: uint(e.OldEndPoint.Column)},
		NewEndPosition: sitter.Point{Row: uint(e.NewEndPoint.Row), Column: uint(e.NewEndPoint.Column)},
	}
}

// validateCleanIncrementalEqualsFresh is the clean half of D8: the
// incremental tree must equal the fresh Go tree including byte ranges and
// fields, which SExpr omits.
func validateCleanIncrementalEqualsFresh(incRoot, freshRoot *gotreesitter.Node, lang *gotreesitter.Language) error {
	if incRoot == nil || freshRoot == nil {
		return fmt.Errorf("go_edit validation (D8 clean): nil root")
	}
	if lang == nil {
		return fmt.Errorf("go_edit validation (D8 clean): nil language")
	}
	incDump := cgoharness.DumpV1FromGo(incRoot, lang)
	freshDump := cgoharness.DumpV1FromGo(freshRoot, lang)
	if len(incDump.Nodes) != len(freshDump.Nodes) {
		return fmt.Errorf("go_edit validation (D8 clean): incremental tree differs from fresh parse of edited source: node count incremental=%d fresh=%d", len(incDump.Nodes), len(freshDump.Nodes))
	}
	for i := range incDump.Nodes {
		if incDump.Nodes[i] != freshDump.Nodes[i] {
			return fmt.Errorf("go_edit validation (D8 clean): incremental tree differs from fresh parse of edited source at %s: incremental=%+v fresh=%+v", incDump.Nodes[i].Path, incDump.Nodes[i], freshDump.Nodes[i])
		}
	}
	return nil
}

// validateD8ErrorHalf is the error half of D8 for ErrReuse grammars: Go's
// incremental tree must equal C's incremental tree and Go's fresh tree must
// equal C's fresh tree; C's two results can differ. It fails closed when the
// incremental root does not span the edited input the way pinned C's
// incremental root does, or is an ERROR root without HasError().
//
// Pinned C starts the root after its leading padding: ts_tree_root_node
// passes ts_subtree_padding(self->root) as the start (C/tree.c:55-56).
// Leading whitespace is padding, and so is a UTF-8 byte order mark at byte 0
// (C/lexer.c:438-441, ts_lexer_start). The root's start is therefore compared
// with C's root start, not with byte 0. The root's end must be the end of the
// edited input, because C's root includes the end-of-input token
// (C/parser.c:1063-1086, ts_parser__accept).
func validateD8ErrorHalf(incRoot, freshRoot *gotreesitter.Node, lang *gotreesitter.Language, cIncRoot, cFreshRoot *sitter.Node, editedLen int) error {
	if incRoot == nil || freshRoot == nil || cIncRoot == nil || cFreshRoot == nil {
		return fmt.Errorf("go_edit validation (D8 error): nil root")
	}
	if incRoot.StartByte() != uint32(cIncRoot.StartByte()) || int(incRoot.EndByte()) != editedLen {
		return fmt.Errorf("go_edit validation (D8 error): incremental root [%d:%d] does not cover edited input of %d bytes (pinned C root [%d:%d])", incRoot.StartByte(), incRoot.EndByte(), editedLen, cIncRoot.StartByte(), cIncRoot.EndByte())
	}
	if (incRoot.IsError() || incRoot.Type(lang) == "ERROR") && !incRoot.HasError() {
		return fmt.Errorf("go_edit validation (D8 error): incremental ERROR root without HasError()")
	}
	if diff := cgoharness.FirstDivergenceDumpV1(incRoot, lang, cIncRoot); diff != nil {
		return fmt.Errorf("go_edit validation (D8 error): incremental tree differs from C incremental tree at %s (%s): go=%s c=%s", diff.Path, diff.Category, diff.GoValue, diff.CValue)
	}
	if diff := cgoharness.FirstDivergenceDumpV1(freshRoot, lang, cFreshRoot); diff != nil {
		return fmt.Errorf("go_edit validation (D8 error): fresh tree differs from C fresh tree at %s (%s): go=%s c=%s", diff.Path, diff.Category, diff.GoValue, diff.CValue)
	}
	return nil
}

// rejectZeroInputEdit rejects a zero stored edit in one place, for both
// validation and execution.
func rejectZeroInputEdit(edit gotreesitter.InputEdit) error {
	if edit == (gotreesitter.InputEdit{}) {
		return fmt.Errorf("go_edit: resolved edit has zero InputEdit")
	}
	return nil
}

// checkedStoredInputEdit requires the stored edit to be non-zero and
// equal to the edit recomputed from the candidate, so validation and
// execution use the same edit.
func checkedStoredInputEdit(source []byte, resolved resolvedEdit) (gotreesitter.InputEdit, error) {
	if err := rejectZeroInputEdit(resolved.InputEdit); err != nil {
		return gotreesitter.InputEdit{}, err
	}
	want := resolved.Candidate.inputEdit(source, resolved.EditedSource)
	if resolved.InputEdit != want {
		return gotreesitter.InputEdit{}, fmt.Errorf("go_edit validation: stored InputEdit %+v differs from recomputed %+v", resolved.InputEdit, want)
	}
	return resolved.InputEdit, nil
}

func validateResolvedEdit(r *runner, source []byte, resolved resolvedEdit) error {
	notifyEditStage("validate")
	oldTree, err := parseGo(r, source)
	if err != nil {
		return err
	}
	defer oldTree.Release()
	if oldTree == nil || oldTree.RootNode() == nil {
		return fmt.Errorf("go_edit validation: nil old root")
	}
	oldErr := oldTree.RootNode().HasError()
	edit, err := checkedStoredInputEdit(source, resolved)
	if err != nil {
		return err
	}
	oldTree.Edit(edit)
	incTree, _, ok, err := parseGoIncremental(r, resolved.EditedSource, oldTree)
	if err != nil {
		return err
	}
	if incTree == nil {
		return fmt.Errorf("go_edit validation: incremental parse returned nil tree")
	}
	defer incTree.Release()
	if !ok {
		return fmt.Errorf("go_edit validation: incremental profile unavailable")
	}
	freshTree, err := parseGo(r, resolved.EditedSource)
	if err != nil {
		return err
	}
	defer freshTree.Release()
	if incTree.RootNode() == nil || freshTree.RootNode() == nil {
		return fmt.Errorf("go_edit validation: nil root")
	}
	// D8 error half, only for ErrReuse grammars and only when the old Go
	// tree, Go's incremental tree, or C's incremental tree has an error
	// (the graduation gate trigger). The fresh tree's error alone does not
	// trigger it. Without ErrReuse the core parses error trees fresh, so
	// the clean half below keeps requiring incremental == fresh.
	if r != nil && r.c != nil && r.cLang != nil && errReuseCertified(r.goLang) {
		cOld := r.c.Parse(source, nil)
		if cOld == nil {
			return fmt.Errorf("go_edit validation (D8 error): C old parse returned nil tree")
		}
		cEdit := cInputEdit(edit)
		cOld.Edit(&cEdit)
		cIncTree := r.c.Parse(resolved.EditedSource, cOld)
		cOld.Close()
		if cIncTree == nil || cIncTree.RootNode() == nil {
			return fmt.Errorf("go_edit validation (D8 error): C incremental parse returned nil tree")
		}
		defer cIncTree.Close()
		if oldErr || incTree.RootNode().HasError() || cIncTree.RootNode().HasError() {
			cFreshTree := r.c.Parse(resolved.EditedSource, nil)
			if cFreshTree == nil || cFreshTree.RootNode() == nil {
				return fmt.Errorf("go_edit validation (D8 error): C fresh parse returned nil tree")
			}
			defer cFreshTree.Close()
			return validateD8ErrorHalf(incTree.RootNode(), freshTree.RootNode(), r.goLang, cIncTree.RootNode(), cFreshTree.RootNode(), len(resolved.EditedSource))
		}
	}
	return validateCleanIncrementalEqualsFresh(incTree.RootNode(), freshTree.RootNode(), r.goLang)
}

type editCandidate struct {
	start       int
	oldEnd      int
	replacement []byte
}

func applyEdit(source []byte, edit editCandidate) []byte {
	out := make([]byte, 0, len(source)-(edit.oldEnd-edit.start)+len(edit.replacement))
	out = append(out, source[:edit.start]...)
	out = append(out, edit.replacement...)
	out = append(out, source[edit.oldEnd:]...)
	return out
}

func (e editCandidate) inputEdit(oldSource, newSource []byte) gotreesitter.InputEdit {
	start := pointAtByte(oldSource, e.start)
	oldEnd := pointAtByte(oldSource, e.oldEnd)
	newEnd := pointAtByte(newSource, e.start+len(e.replacement))
	return gotreesitter.InputEdit{
		StartByte:   uint32(e.start),
		OldEndByte:  uint32(e.oldEnd),
		NewEndByte:  uint32(e.start + len(e.replacement)),
		StartPoint:  start,
		OldEndPoint: oldEnd,
		NewEndPoint: newEnd,
	}
}

func pointAtByte(source []byte, offset int) gotreesitter.Point {
	pointAtByteCalls++
	if offset < 0 {
		offset = 0
	}
	if offset > len(source) {
		offset = len(source)
	}
	var row, col uint32
	for _, b := range source[:offset] {
		if b == '\n' {
			row++
			col = 0
		} else {
			col++
		}
	}
	return gotreesitter.Point{Row: row, Column: col}
}

func runGoQuery(r *runner, tree *gotreesitter.Tree, source []byte, queryText string) (uint64, queryTimingStats, error) {
	// Main resolves GOT_PARSE_PHASE_TIMING once (canonical "1" or unset)
	// into runner.phaseTiming; direct callers that only set the env var
	// get the same boolean parse here instead of a nonempty check.
	timingEnabled := r != nil && r.phaseTiming
	if !timingEnabled {
		if v, err := parseTimingBoolValue(os.Getenv("GOT_PARSE_PHASE_TIMING")); err == nil && v {
			timingEnabled = true
		}
	}
	timing := queryTimingStats{}
	compileStart := time.Time{}
	if timingEnabled {
		compileStart = queryPhaseNow()
	}
	q, err := gotreesitter.NewQuery(queryText, r.goLang)
	if err != nil {
		return 0, timing, err
	}
	if timingEnabled {
		timing.compileNS = queryPhaseNow().Sub(compileStart).Nanoseconds()
	}
	execStart := time.Time{}
	rootStart := time.Time{}
	cursorStart := time.Time{}
	if timingEnabled {
		execStart = queryPhaseNow()
		rootStart = queryPhaseNow()
	}
	root := tree.RootNode()
	if timingEnabled {
		timing.rootNS = queryPhaseNow().Sub(rootStart).Nanoseconds()
		cursorStart = queryPhaseNow()
	}
	cursor := q.Exec(root, r.goLang, source)
	var captures uint64
	for {
		match, ok := cursor.NextMatch()
		if !ok {
			break
		}
		captures += uint64(len(match.Captures))
	}
	if timingEnabled {
		timing.cursorNS = queryPhaseNow().Sub(cursorStart).Nanoseconds()
		timing.execNS = queryPhaseNow().Sub(execStart).Nanoseconds()
	}
	return captures, timing, nil
}

func queryParity(r *runner, goTree *gotreesitter.Tree, cTree *sitter.Tree, source []byte, queryText string) (bool, error) {
	goMatches, err := collectGoQueryMatches(r, goTree, source, queryText)
	if err != nil {
		return false, err
	}
	cMatches, err := collectCQueryMatches(r, cTree, source, queryText)
	if err != nil {
		return false, err
	}
	gb, _ := json.Marshal(goMatches)
	cb, _ := json.Marshal(cMatches)
	return bytes.Equal(gb, cb), nil
}

type highlightCapture struct {
	Name      string `json:"name"`
	StartByte uint32 `json:"start_byte"`
	EndByte   uint32 `json:"end_byte"`
}

func highlightParity(r *runner, goTree *gotreesitter.Tree, cTree *sitter.Tree, source []byte, queryText string) (bool, string, error) {
	goCaps, err := collectGoHighlightCaptures(r, goTree, queryText)
	if err != nil {
		return false, "", err
	}
	cCaps, err := collectCHighlightCaptures(r, cTree, source, queryText)
	if err != nil {
		return false, "", err
	}
	gb, _ := json.Marshal(goCaps)
	cb, _ := json.Marshal(cCaps)
	if bytes.Equal(gb, cb) {
		return true, "", nil
	}
	onlyGo, onlyC := diffHighlightCaptures(goCaps, cCaps)
	return false, formatHighlightCaptureMismatch(onlyGo, onlyC), nil
}

func collectGoHighlightCaptures(r *runner, tree *gotreesitter.Tree, queryText string) ([]highlightCapture, error) {
	q, err := gotreesitter.NewQuery(queryText, r.goLang)
	if err != nil {
		return nil, err
	}
	matches := q.Execute(tree)
	var caps []highlightCapture
	for _, m := range matches {
		for _, capture := range m.Captures {
			if capture.Node == nil || !includeHighlightCaptureName(capture.Name) {
				continue
			}
			caps = append(caps, highlightCapture{
				Name:      capture.Name,
				StartByte: capture.Node.StartByte(),
				EndByte:   capture.Node.EndByte(),
			})
		}
	}
	return deduplicateHighlightCaptures(caps), nil
}

func collectCHighlightCaptures(r *runner, tree *sitter.Tree, source []byte, queryText string) ([]highlightCapture, error) {
	query, err := sitter.NewQuery(r.cLang, queryText)
	if err != nil {
		return nil, err
	}
	defer query.Close()
	cursor := sitter.NewQueryCursor()
	defer cursor.Close()
	names := query.CaptureNames()
	iter := cursor.Matches(query, tree.RootNode(), source)
	var caps []highlightCapture
	for {
		m := iter.Next()
		if m == nil {
			break
		}
		ok, predErr := cQueryMatchSatisfiesGeneralPredicates(m, query, source)
		if predErr != nil {
			return nil, predErr
		}
		if !ok {
			continue
		}
		for _, capture := range m.Captures {
			name := ""
			if int(capture.Index) < len(names) {
				name = names[capture.Index]
			}
			if !includeHighlightCaptureName(name) {
				continue
			}
			caps = append(caps, highlightCapture{
				Name:      name,
				StartByte: uint32(capture.Node.StartByte()),
				EndByte:   uint32(capture.Node.EndByte()),
			})
		}
	}
	return deduplicateHighlightCaptures(caps), nil
}

func includeHighlightCaptureName(name string) bool {
	name = strings.TrimSpace(name)
	return name != "" && !strings.HasPrefix(name, "_")
}

func deduplicateHighlightCaptures(caps []highlightCapture) []highlightCapture {
	sort.Slice(caps, func(i, j int) bool {
		if caps[i].StartByte != caps[j].StartByte {
			return caps[i].StartByte < caps[j].StartByte
		}
		if caps[i].EndByte != caps[j].EndByte {
			return caps[i].EndByte < caps[j].EndByte
		}
		return caps[i].Name < caps[j].Name
	})
	out := caps[:0]
	var prev highlightCapture
	for i, cap := range caps {
		if i > 0 && cap == prev {
			continue
		}
		out = append(out, cap)
		prev = cap
	}
	return out
}

func diffHighlightCaptures(goCaps, cCaps []highlightCapture) (onlyGo, onlyC []highlightCapture) {
	type capKey struct {
		name      string
		startByte uint32
		endByte   uint32
	}
	goSet := make(map[capKey]bool, len(goCaps))
	for _, c := range goCaps {
		goSet[capKey{c.Name, c.StartByte, c.EndByte}] = true
	}
	cSet := make(map[capKey]bool, len(cCaps))
	for _, c := range cCaps {
		cSet[capKey{c.Name, c.StartByte, c.EndByte}] = true
	}
	for _, c := range goCaps {
		if !cSet[capKey{c.Name, c.StartByte, c.EndByte}] {
			onlyGo = append(onlyGo, c)
		}
	}
	for _, c := range cCaps {
		if !goSet[capKey{c.Name, c.StartByte, c.EndByte}] {
			onlyC = append(onlyC, c)
		}
	}
	return onlyGo, onlyC
}

func formatHighlightCaptureMismatch(onlyGo, onlyC []highlightCapture) string {
	var b strings.Builder
	fmt.Fprintf(&b, "capture mismatch go_only=%d c_only=%d", len(onlyGo), len(onlyC))
	if len(onlyGo) > 0 {
		fmt.Fprintf(&b, " first_go_only=%s", formatHighlightCapture(onlyGo[0]))
	}
	if len(onlyC) > 0 {
		fmt.Fprintf(&b, " first_c_only=%s", formatHighlightCapture(onlyC[0]))
	}
	return b.String()
}

func formatHighlightCapture(c highlightCapture) string {
	return fmt.Sprintf("@%s[%d:%d]", c.Name, c.StartByte, c.EndByte)
}

func cQueryMatchSatisfiesGeneralPredicates(m *sitter.QueryMatch, query *sitter.Query, source []byte) (bool, error) {
	if m == nil || query == nil {
		return true, nil
	}
	for _, pred := range query.GeneralPredicates(m.PatternIndex) {
		switch pred.Operator {
		case "lua-match?":
			if len(pred.Args) != 2 || pred.Args[0].CaptureId == nil || pred.Args[1].String == nil {
				return false, fmt.Errorf("malformed lua-match? predicate: want capture and pattern arguments, got %d args", len(pred.Args))
			}
			rx, err := luapattern.Compile(*pred.Args[1].String)
			if err != nil {
				return false, fmt.Errorf("lua-match? pattern %q: %w", *pred.Args[1].String, err)
			}
			texts, err := cCaptureTextsForID(m, *pred.Args[0].CaptureId, source)
			if err != nil {
				return false, err
			}
			// Production semantics: an absent capture satisfies the
			// predicate, and every bound node must match.
			for _, text := range texts {
				if !rx.MatchString(text) {
					return false, nil
				}
			}
		case "set!", "offset!", "strip!":
			// Known non-filtering directives: they do not decide whether
			// a match is included, so they never filter ordinary matches.
			continue
		default:
			return false, fmt.Errorf("unsupported filtering predicate #%s: general predicates other than #lua-match? are not evaluated by this harness", pred.Operator)
		}
	}
	return true, nil
}

func cCaptureTextsForID(m *sitter.QueryMatch, captureID uint, source []byte) ([]string, error) {
	var texts []string
	for _, capture := range m.Captures {
		if uint(capture.Index) != captureID {
			continue
		}
		if capture.Node.Id() == 0 {
			return nil, fmt.Errorf("lua-match? capture %d has no node in match", captureID)
		}
		start := uint32(capture.Node.StartByte())
		end := uint32(capture.Node.EndByte())
		if start > end || end > uint32(len(source)) {
			return nil, fmt.Errorf("lua-match? capture %d bytes [%d:%d] out of range for %d-byte source", captureID, start, end, len(source))
		}
		texts = append(texts, string(source[start:end]))
	}
	return texts, nil
}

func collectGoQueryMatches(r *runner, tree *gotreesitter.Tree, source []byte, queryText string) ([]queryMatch, error) {
	q, err := gotreesitter.NewQuery(queryText, r.goLang)
	if err != nil {
		return nil, err
	}
	cursor := q.Exec(tree.RootNode(), r.goLang, source)
	var matches []queryMatch
	for {
		m, ok := cursor.NextMatch()
		if !ok {
			break
		}
		snap := queryMatch{PatternIndex: m.PatternIndex}
		for _, capture := range m.Captures {
			if capture.Node == nil {
				continue
			}
			snap.Captures = append(snap.Captures, queryCapture{
				Name:      capture.Name,
				Type:      capture.Node.Type(r.goLang),
				Named:     capture.Node.IsNamed(),
				StartByte: capture.Node.StartByte(),
				EndByte:   capture.Node.EndByte(),
				Text:      capture.Text(source),
			})
		}
		matches = append(matches, snap)
	}
	return matches, nil
}

func collectCQueryMatches(r *runner, tree *sitter.Tree, source []byte, queryText string) ([]queryMatch, error) {
	query, err := sitter.NewQuery(r.cLang, queryText)
	if err != nil {
		return nil, err
	}
	defer query.Close()
	cursor := sitter.NewQueryCursor()
	defer cursor.Close()
	names := query.CaptureNames()
	iter := cursor.Matches(query, tree.RootNode(), source)
	var matches []queryMatch
	for {
		m := iter.Next()
		if m == nil {
			break
		}
		ok, predErr := cQueryMatchSatisfiesGeneralPredicates(m, query, source)
		if predErr != nil {
			return nil, predErr
		}
		if !ok {
			continue
		}
		snap := queryMatch{PatternIndex: int(m.PatternIndex)}
		for _, capture := range m.Captures {
			name := ""
			if int(capture.Index) < len(names) {
				name = names[capture.Index]
			}
			start := uint32(capture.Node.StartByte())
			end := uint32(capture.Node.EndByte())
			if start > end || end > uint32(len(source)) {
				return nil, fmt.Errorf("C query capture %q has out-of-range bytes [%d,%d) for %d-byte source", name, start, end, len(source))
			}
			snap.Captures = append(snap.Captures, queryCapture{
				Name:      name,
				Type:      capture.Node.Kind(),
				Named:     capture.Node.IsNamed(),
				StartByte: start,
				EndByte:   end,
				Text:      string(source[start:end]),
			})
		}
		matches = append(matches, snap)
	}
	return matches, nil
}

func walkCursor(tree *gotreesitter.Tree) uint64 {
	cursor := gotreesitter.NewTreeCursorFromTree(tree)
	var count uint64
	var walk func()
	walk = func() {
		if cursor.CurrentNode() == nil {
			return
		}
		count++
		if cursor.GotoFirstChild() {
			for {
				walk()
				if !cursor.GotoNextSibling() {
					break
				}
			}
			cursor.GotoParent()
		}
	}
	walk()
	return count
}

func touchParentSibling(root *gotreesitter.Node) {
	var walk func(*gotreesitter.Node)
	walk = func(n *gotreesitter.Node) {
		if n == nil {
			return
		}
		_ = n.Parent()
		_ = n.NextSibling()
		_ = n.PrevSibling()
		for i := 0; i < n.ChildCount(); i++ {
			walk(n.Child(i))
		}
	}
	walk(root)
}

func buildRow(common commonFields, s sample, mode string, count int, parity paritySummary, measurement runMeasurement) reportRow {
	row := reportRow{
		Schema:              resultSchema,
		Repo:                common.Repo,
		Commit:              common.Commit,
		Branch:              common.Branch,
		GoVersion:           common.GoVersion,
		DockerImage:         common.DockerImage,
		CPULimit:            common.CPULimit,
		MemoryLimit:         common.MemoryLimit,
		Language:            s.Language,
		Corpus:              s.Set,
		Sample:              s.RelPath,
		Mode:                mode,
		RunID:               common.RunID,
		SourceSHA256:        s.SHA256,
		Bytes:               s.Bytes,
		Iterations:          len(measurement.durations),
		RequestedIterations: count,
		BOp:                 0,
		AllocsOp:            0,
		RSSKB:               maxRSSKB(),
		Parity:              parity,
		Runtime:             measurement.runtime,
	}
	if len(measurement.durations) > 0 {
		row.MedianNS = median(measurement.durations)
		row.MeanNS = mean(measurement.durations)
		row.P95NS = percentile(measurement.durations, 0.95)
		row.BOp = int64(measurement.bytes / uint64(len(measurement.durations)))
		row.AllocsOp = float64(measurement.allocs) / float64(len(measurement.durations))
	}
	if measurement.err != nil {
		row.Error = measurement.err.Error()
	}
	return row
}

func errorRow(common commonFields, s sample, mode string, count int, err error) reportRow {
	return reportRow{
		Schema:              resultSchema,
		Repo:                common.Repo,
		Commit:              common.Commit,
		Branch:              common.Branch,
		GoVersion:           common.GoVersion,
		DockerImage:         common.DockerImage,
		CPULimit:            common.CPULimit,
		MemoryLimit:         common.MemoryLimit,
		Language:            s.Language,
		Corpus:              s.Set,
		Sample:              s.RelPath,
		Mode:                mode,
		RunID:               common.RunID,
		SourceSHA256:        s.SHA256,
		Bytes:               s.Bytes,
		Iterations:          0,
		RequestedIterations: count,
		RSSKB:               maxRSSKB(),
		Parity:              paritySummary{Error: err.Error()},
		Error:               err.Error(),
		Blocker:             "parity_blocked",
	}
}

func gateRow(common commonFields, s sample, count int, parity paritySummary) reportRow {
	blocker := "unclassified"
	if parity.Error != "" {
		blocker = "parity_blocked"
	}
	return reportRow{
		Schema:              resultSchema,
		Repo:                common.Repo,
		Commit:              common.Commit,
		Branch:              common.Branch,
		GoVersion:           common.GoVersion,
		DockerImage:         common.DockerImage,
		CPULimit:            common.CPULimit,
		MemoryLimit:         common.MemoryLimit,
		Language:            s.Language,
		Corpus:              s.Set,
		Sample:              s.RelPath,
		Mode:                "correctness_gate",
		RunID:               common.RunID,
		SourceSHA256:        s.SHA256,
		Bytes:               s.Bytes,
		Iterations:          0,
		RequestedIterations: count,
		RSSKB:               maxRSSKB(),
		Parity:              parity,
		Error:               parity.Error,
		Blocker:             blocker,
	}
}

func classify(row reportRow) string {
	if row.Parity.Error != "" {
		return "parity_blocked"
	}
	if row.Error != "" {
		return "mode_error"
	}
	if row.Mode == "go_cursor_walk" && row.Runtime.FinalChildRangeDrains > 0 {
		return "cursor_payback_gap"
	}
	if row.Mode == "go_parse_query" && row.Runtime.FinalChildRangeDrains > 0 {
		return "query_payback_gap"
	}
	if row.Mode == "go_edit" && row.Runtime.PublicNodesMaterialized > 0 {
		return "edit_incremental_gap"
	}
	return "unclassified"
}

func pairedParseGapRows(rows []reportRow, lang string) []parsegap.Row {
	var out []parsegap.Row
	for _, row := range rows {
		if row.Language != lang {
			continue
		}
		out = append(out, parsegap.Row{
			Key:      parsegap.SampleKey{RunID: row.RunID, Language: row.Language, Corpus: row.Corpus, Sample: row.Sample, SourceSHA256: row.SourceSHA256},
			Mode:     row.Mode,
			MedianNS: row.MedianNS,
			Error:    row.Error,
			Clean:    row.Parity.Clean,
		})
	}
	return out
}

func pairedRatioText(rows []parsegap.Row, numerator, denominator string) (string, parsegap.Result) {
	res := parsegap.PairedRatio(rows, numerator, denominator)
	if !res.OK {
		return "n/a", res
	}
	return fmt.Sprintf("%.2fx", res.Ratio), res
}

func renderSummary(rows []reportRow, languageOrder []string) string {
	type key struct {
		lang string
		mode string
	}
	by := make(map[key][]reportRow)
	for _, row := range rows {
		by[key{row.Language, row.Mode}] = append(by[key{row.Language, row.Mode}], row)
	}
	langs := make([]string, 0)
	seenLang := map[string]struct{}{}
	for _, row := range rows {
		if _, ok := seenLang[row.Language]; ok {
			continue
		}
		seenLang[row.Language] = struct{}{}
		langs = append(langs, row.Language)
	}
	order := languageOrderIndex(languageOrder)
	sort.Slice(langs, func(i, j int) bool {
		return languageLess(langs[i], langs[j], order)
	})

	var b strings.Builder
	fmt.Fprintf(&b, "# Parse Gap Report\n\n")
	fmt.Fprintf(&b, "Corpus-policy split: `clean_ratio`/`error_ratio` score the same go_full/cgo_full ratio as `go_full/cgo` but restricted to samples whose Go parse produced an accepted full-span tree (root starts at or before the first non-padding byte and at the same byte as the C root and ends at len(source), no ERROR nodes, no early stop) versus samples that did not; `clean_files`/`error_files`/`error_share` report the underlying per-language file counts so a language cannot look artificially slow (or fast) from an error-dense corpus without that being visible.\n\n")
	fmt.Fprintf(&b, "| lang | samples | parse | highlight | query | go_full/cgo | go_no_tree/cgo | go_query/cgo | go_edit | noop | clean_ratio | error_ratio | clean_files | error_files | error_share | blocker |\n")
	fmt.Fprintf(&b, "| --- | ---: | --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |\n")
	var pairedNotes []string
	for _, lang := range langs {
		sampleCount := uniqueSamples(rows, lang)
		blockers := map[string]struct{}{}
		for _, row := range rows {
			if row.Language != lang {
				continue
			}
			if row.Blocker != "" && row.Blocker != "unclassified" {
				blockers[row.Blocker] = struct{}{}
			}
		}
		goEdit := averageMedian(by[key{lang, "go_edit"}])
		goNoop := averageMedian(by[key{lang, "go_noop_incremental"}])
		prows := pairedParseGapRows(rows, lang)
		fullText, fullRes := pairedRatioText(prows, "go_full", "cgo_full")
		queryText, queryRes := pairedRatioText(prows, "go_parse_query", "cgo_full")
		cleanText, cleanRes := pairedRatioText(parsegap.FilterClean(prows, true), "go_full", "cgo_full")
		errorText, errorRes := pairedRatioText(parsegap.FilterClean(prows, false), "go_full", "cgo_full")
		pairedNotes = append(pairedNotes, fmt.Sprintf("- %s paired ratios: go_full/cgo_full matched=%d missing=%d; go_parse_query/cgo_full matched=%d missing=%d; clean matched=%d missing=%d; error matched=%d missing=%d; go_no_tree unavailable", lang, fullRes.Matched, fullRes.Missing, queryRes.Matched, queryRes.Missing, cleanRes.Matched, cleanRes.Missing, errorRes.Matched, errorRes.Missing))
		cleanFileCount, errorFileCount := cleanErrorFileCounts(rows, lang)
		fmt.Fprintf(&b, "| %s | %d | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %d | %d | %s | %s |\n",
			lang,
			sampleCount,
			parseGateString(rows, lang),
			boolGateString(rows, lang, func(p paritySummary) *bool { return p.Highlight }),
			boolGateString(rows, lang, func(p paritySummary) *bool { return p.Query }),
			fullText,
			"n/a",
			queryText,
			nsString(goEdit),
			nsString(goNoop),
			cleanText,
			errorText,
			cleanFileCount,
			errorFileCount,
			fileShareString(errorFileCount, cleanFileCount+errorFileCount),
			joinSet(blockers),
		)
	}
	if len(pairedNotes) > 0 {
		fmt.Fprintf(&b, "\nPaired-sample counts:\n\n")
		for _, note := range pairedNotes {
			fmt.Fprintf(&b, "%s\n", note)
		}
	}
	return b.String()
}

// cleanErrorFileCounts reports how many unique corpus samples for lang were
// classified as an accepted full-span clean tree per paritySummary.Clean
// versus not. Each sample is counted once even
// though it may appear across several timing modes.
func cleanErrorFileCounts(rows []reportRow, lang string) (clean, errorCount int) {
	seen := map[string]bool{}
	for _, row := range rows {
		if row.Language != lang {
			continue
		}
		if _, ok := seen[row.Sample]; ok {
			continue
		}
		seen[row.Sample] = row.Parity.Clean
	}
	for _, isClean := range seen {
		if isClean {
			clean++
		} else {
			errorCount++
		}
	}
	return clean, errorCount
}

// fileShareString reports what share of total files were error files,
// formatted as a percentage; it reports "n/a" only when there is no file
// count to compute a share from (as opposed to a genuine 0%).
func fileShareString(errorFiles, total int) string {
	if total <= 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.1f%%", 100*float64(errorFiles)/float64(total))
}

func parseGateString(rows []reportRow, lang string) string {
	seen := false
	for _, row := range rows {
		if row.Language != lang {
			continue
		}
		seen = true
		if !row.Parity.Deep {
			return "fail"
		}
	}
	if !seen {
		return "n/a"
	}
	return "ok"
}

func boolGateString(rows []reportRow, lang string, value func(paritySummary) *bool) string {
	seen := false
	for _, row := range rows {
		if row.Language != lang {
			continue
		}
		v := value(row.Parity)
		if v == nil {
			continue
		}
		seen = true
		if !*v {
			return "fail"
		}
	}
	if !seen {
		return "n/a"
	}
	return "ok"
}

func uniqueSamples(rows []reportRow, lang string) int {
	seen := map[string]struct{}{}
	for _, row := range rows {
		if row.Language == lang {
			seen[row.Sample] = struct{}{}
		}
	}
	return len(seen)
}

func averageMedian(rows []reportRow) int64 {
	if len(rows) == 0 {
		return 0
	}
	var total int64
	var n int64
	for _, row := range rows {
		if row.MedianNS > 0 && row.Error == "" {
			total += row.MedianNS
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return total / n
}

func ratioString(num, den int64) string {
	if num <= 0 || den <= 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.2fx", float64(num)/float64(den))
}

func nsString(ns int64) string {
	if ns <= 0 {
		return "n/a"
	}
	switch {
	case ns >= 1_000_000:
		return fmt.Sprintf("%.2fms", float64(ns)/1_000_000)
	case ns >= 1_000:
		return fmt.Sprintf("%.2fus", float64(ns)/1_000)
	default:
		return fmt.Sprintf("%dns", ns)
	}
}

func joinSet(set map[string]struct{}) string {
	if len(set) == 0 {
		return "none"
	}
	values := make([]string, 0, len(set))
	for value := range set {
		values = append(values, value)
	}
	sort.Strings(values)
	return strings.Join(values, ",")
}

func collectSamples(repoRoot string, manifest corpusManifest, selected map[string]struct{}, languageOrder []string) ([]sample, error) {
	var out []sample
	for _, set := range manifest.Sets {
		if _, ok := selected[set.Language]; !ok {
			continue
		}
		files, err := filesForSet(repoRoot, set)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", set.Name, err)
		}
		for _, path := range files {
			src, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("%s: read %s: %w", set.Name, path, err)
			}
			hash := sha256.Sum256(src)
			rel := relOrAbs(repoRoot, path)
			out = append(out, sample{
				Set:      set.Name,
				Language: set.Language,
				Path:     path,
				RelPath:  rel,
				Bytes:    len(src),
				Source:   src,
				SHA256:   hex.EncodeToString(hash[:]),
			})
		}
	}
	order := languageOrderIndex(languageOrder)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Language != out[j].Language {
			return languageLess(out[i].Language, out[j].Language, order)
		}
		if out[i].Set != out[j].Set {
			return out[i].Set < out[j].Set
		}
		return out[i].RelPath < out[j].RelPath
	})
	return out, nil
}

func languageOrderIndex(languages []string) map[string]int {
	out := make(map[string]int, len(languages))
	for i, lang := range languages {
		if _, ok := out[lang]; !ok {
			out[lang] = i
		}
	}
	return out
}

func languageLess(a, b string, order map[string]int) bool {
	ai, aok := order[a]
	bi, bok := order[b]
	switch {
	case aok && bok && ai != bi:
		return ai < bi
	case aok && !bok:
		return true
	case !aok && bok:
		return false
	default:
		return a < b
	}
}

func filesForSet(repoRoot string, set corpusSetSpec) ([]string, error) {
	var files []string
	for _, file := range set.Files {
		path := resolvePath(repoRoot, file)
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("declared file %q unavailable: %w", file, err)
		}
		if info.IsDir() {
			return nil, fmt.Errorf("declared file %q is a directory", file)
		}
		if includeFile(path, set) {
			files = append(files, path)
		}
	}
	roots := set.Roots
	if set.Root != "" {
		roots = append([]string{set.Root}, roots...)
	}
	for _, root := range roots {
		rootPath := resolvePath(repoRoot, root)
		if _, err := os.Stat(rootPath); err != nil {
			return nil, fmt.Errorf("declared root %q unavailable: %w", root, err)
		}
		err := filepath.WalkDir(rootPath, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			if includeFile(path, set) {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if set.Order == "largest" {
		sort.Slice(files, func(i, j int) bool {
			return fileSize(files[i]) > fileSize(files[j])
		})
	} else {
		sort.Strings(files)
	}
	if set.MaxFiles > 0 && len(files) > set.MaxFiles {
		files = files[:set.MaxFiles]
	}
	return files, nil
}

func includeFile(path string, set corpusSetSpec) bool {
	if set.MaxFileBytes > 0 && fileSize(path) > set.MaxFileBytes {
		return false
	}
	if len(set.Include) == 0 {
		return true
	}
	base := filepath.Base(path)
	for _, pattern := range set.Include {
		if ok, _ := filepath.Match(pattern, base); ok {
			return true
		}
	}
	return false
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

func (m queryManifest) byLanguage() map[string][]querySpec {
	out := make(map[string][]querySpec)
	for _, q := range m.Queries {
		out[q.Language] = append(out[q.Language], q)
	}
	return out
}

func (m editManifest) byLanguage() map[string][]editSpec {
	out := make(map[string][]editSpec)
	for _, e := range m.Fixtures {
		if e.Language == "" {
			continue
		}
		out[e.Language] = append(out[e.Language], e)
	}
	return out
}

func median(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	cp := append([]int64(nil), values...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	mid := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[mid]
	}
	return (cp[mid-1] + cp[mid]) / 2
}

func mean(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	var total int64
	for _, value := range values {
		total += value
	}
	return total / int64(len(values))
}

func percentile(values []int64, p float64) int64 {
	if len(values) == 0 {
		return 0
	}
	cp := append([]int64(nil), values...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	idx := int(math.Ceil(float64(len(cp))*p)) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

func maxRSSKB() int64 {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		return 0
	}
	return usage.Maxrss
}

func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := map[string]struct{}{}
	for _, part := range parts {
		value := canonicalLanguage(strings.TrimSpace(part))
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func canonicalLanguage(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "js":
		return "javascript"
	case "ts":
		return "typescript"
	case "c++", "cplusplus":
		return "cpp"
	case "c#", "csharp":
		return "c_sharp"
	case "c_lang":
		return "c"
	default:
		return strings.ToLower(strings.TrimSpace(value))
	}
}

func resolveRepoRoot(flagValue string) (string, error) {
	if strings.TrimSpace(flagValue) != "" {
		return filepath.Abs(flagValue)
	}
	if out := gitOutput(".", "rev-parse", "--show-toplevel"); out != "" {
		return out, nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if fileExists(filepath.Join(wd, "go.mod")) && fileExists(filepath.Join(wd, "cgo_harness", "go.mod")) {
			return wd, nil
		}
		parent := filepath.Dir(wd)
		if parent == wd {
			break
		}
		wd = parent
	}
	return "", fmt.Errorf("could not autodetect repo root")
}

func resolvePath(repoRoot, path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(repoRoot, path)
}

func relOrAbs(root, path string) string {
	if rel, err := filepath.Rel(root, path); err == nil {
		return rel
	}
	return path
}

func loadJSONFile[T any](path string) (T, error) {
	var out T
	b, err := os.ReadFile(path)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return out, err
	}
	return out, nil
}

func writeJSON(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(value)
}

func sha256File(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func gitOutput(dir string, args ...string) string {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func captureEnvironment() map[string]string {
	keys := []string{
		"GOMAXPROCS",
		"GOMEMLIMIT",
		"GOT_PARSE_PHASE_TIMING",
		"GTS_PARSE_GAP_DOCKER_IMAGE",
		"GTS_PARSE_GAP_CPUS",
		"GTS_PARSE_GAP_MEMORY",
	}
	out := make(map[string]string)
	for _, key := range keys {
		if value, ok := os.LookupEnv(key); ok {
			out[key] = value
		}
	}
	return out
}

func getenvDefault(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "parse_gap_report: "+format+"\n", args...)
	os.Exit(1)
}
