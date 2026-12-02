package mediacmd

// ── engine_run's ffmpeg: the options an app may give ────────────────────
//
// A closed list (task #388, second review). Up to the first 0.63 candidate
// the options that open a file or an address were a list of refusals, and
// one that was not on it (-attach) opened whatever it was given, past the
// input guard. Now an option is one of these, or it is refused:
//
//   - commandMainOptions: ffmpeg's own options (fftools/ffmpeg_opt.c and
//     opt_common.h of ffmpeg 8.1) that take a value and open nothing - a
//     codec, a time, a map, a size, metadata text;
//   - commandFileOptions: the ones whose value is a file, held to a bare
//     name in the run directory (an attachment, a two-pass log);
//   - commandStringOptions: codec and format options whose value is text
//     and that open nothing (an encoder's preset, its own parameter list);
//   - commandTypedOptions: every other codec, format, scaler and resampler
//     option of the codecs and of the formats engine_run allows, as filex's
//     image builds ffmpeg 8.1.3, whose value is a number, a flag set, a
//     size, a rate, a pixel or sample format, a channel layout, a colour or
//     a duration - a type that cannot name a file or an address. Generated
//     from `ffmpeg -h full`: an option whose name is a string anywhere in
//     that listing is not here, nor are mov's external references, image2's
//     path metadata and QSV's plugins. A newer ffmpeg's new options are not
//     on it until they are read and added;
//   - commandHardwareOptions: options of the graphics card encoders the
//     image's ffmpeg is built without (Alpine's has no NVENC), typed from
//     ffmpeg's source, that a server with its own ffmpeg and filex-video's
//     command lines use.
//
// The value of every option but the file ones, the graphs and -i is also
// held to "no protocol" (protocolRe), except the codecs' own lists
// (commandListOption), which may start with a word and a colon and are held
// to "no drive" (listDriveRe): their values may name a file the encoder
// opens in the run directory (x264's `stats=`).

// commandMainOptions are ffmpeg's own options that take a value and open
// nothing.
var commandMainOptions = map[string]bool{
	"c": true, "codec": true, "map": true, "map_metadata": true, "map_chapters": true, "t": true, "to": true,
	"fs": true, "ss": true, "sseof": true, "seek_timestamp": true, "isync": true, "itsoffset": true,
	"itsscale": true, "timestamp": true, "metadata": true, "program": true, "stream_group": true,
	"dframes": true, "timelimit": true, "readrate": true, "readrate_initial_burst": true,
	"readrate_catchup": true, "target": true, "frame_drop_threshold": true, "copytb": true,
	"shortest_buf_duration": true, "dts_delta_threshold": true, "dts_error_threshold": true,
	"abort_on": true, "copypriorss": true, "frames": true, "tag": true, "q": true, "qscale": true,
	"profile": true, "filter_threads": true, "filter_buffered_frames": true, "reinit_filter": true,
	"drop_changed": true, "filter_complex_threads": true, "print_graphs_format": true, "stats_period": true,
	"stream_loop": true, "max_error_rate": true, "discard": true, "disposition": true,
	"thread_queue_size": true, "bits_per_raw_sample": true, "vframes": true, "r": true, "fpsmax": true,
	"s": true, "aspect": true, "pix_fmt": true, "display_rotation": true, "rc_override": true,
	"vcodec": true, "timecode": true, "pass": true, "vstats_version": true, "intra_matrix": true,
	"inter_matrix": true, "chroma_intra_matrix": true, "vtag": true, "fps_mode": true, "streamid": true,
	"force_key_frames": true, "b": true, "hwaccel": true, "hwaccel_device": true,
	"hwaccel_output_format": true, "apply_cropping": true, "aframes": true, "aq": true, "ar": true,
	"ac": true, "acodec": true, "ab": true, "apad": true, "atag": true, "sample_fmt": true,
	"channel_layout": true, "ch_layout": true, "guess_layout_max": true, "scodec": true, "stag": true,
	"canvas_size": true, "muxdelay": true, "muxpreload": true, "time_base": true, "enc_time_base": true,
	"bsf": true, "max_muxing_queue_size": true, "muxing_queue_data_threshold": true, "dcodec": true,
	"vaapi_device": true, "qsv_device": true, "init_hw_device": true, "filter_hw_device": true,
	"adrift_threshold": true, "top": true, "vsync": true,
	"loglevel": true, "v": true, "max_alloc": true, "cpuflags": true, "cpucount": true,
}

// commandFileOptions are the options whose value is a file ffmpeg or an
// encoder opens: a bare name in the run directory, like an input's.
// (libx264's own `stats` file is not reachable: `-stats` is ffmpeg's flag.)
var commandFileOptions = map[string]bool{
	"attach": true, "passlogfile": true, "x265-stats": true,
}

// commandStringOptions are codec and format options whose value is text
// and that open nothing: an encoder's preset, tune, profile and level, its
// own parameter list, a brand or vendor tag, an image pipe's pixel format.
var commandStringOptions = map[string]bool{
	"preset": true, "tune": true, "profile": true, "level": true, "framerate": true, "pixel_format": true,
	"x264-params": true, "x264opts": true, "x265-params": true, "svtav1-params": true, "aom-params": true,
	"rav1e-params": true, "ts-parameters": true, "qsv_params": true, "partitions": true, "deblock": true,
	"psy-rd": true, "wpredp": true, "rc_eq": true, "gop_timecode": true, "brand": true, "vendor": true,
	"hash": true, "layer": true, "layer_rates": true, "sub_charenc": true,
}

// commandHardwareOptions are graphics card encoder options the image's
// ffmpeg does not list, with a type that cannot name a file: NVENC's rate
// control (`-rc vbr`; libavcodec/nvenc_h264.c of 8.0: AV_OPT_TYPE_INT with
// named values), which filex-video writes for NVENC.
var commandHardwareOptions = map[string]bool{
	"rc": true,
}

// commandTypedOptions: see the comment at the top. Generated, sorted.
var commandTypedOptions = map[string]bool{
	"8x8dct": true, "a53cc": true, "aac_coder": true, "aac_is": true, "aac_ms": true, "aac_pce": true,
	"aac_pns": true, "aac_tns": true, "abr": true, "ad_conv_type": true, "adaptive_b": true, "adaptive_i": true,
	"advanced_editlist": true, "aiv": true, "alllayers": true, "allow_raw_vfw": true, "alpha_bits": true,
	"alpha_mode": true, "alphablend": true, "alternate_scan": true, "analyzeduration": true, "application": true,
	"apply_defdispwin": true, "apply_phase_inv": true, "apply_trc": true, "aq-mode": true, "aq-strength": true,
	"arnr-max-frames": true, "arnr-maxframes": true, "arnr-strength": true, "arnr-type": true,
	"arnr_max_frames": true, "arnr_strength": true, "arnr_type": true, "async": true, "async_depth": true,
	"atomic_writing": true, "aud": true, "audio_preload": true, "audio_service_type": true, "auto-alt-ref": true,
	"avbr_accuracy": true, "avbr_convergence": true, "avcintra-class": true, "avioflags": true,
	"avoid_negative_ts": true, "b-bias": true, "b-pyramid": true, "b_depth": true, "b_qfactor": true,
	"b_qoffset": true, "b_sensitivity": true, "b_strategy": true, "bf": true, "bidir_refine": true,
	"bitrate_limit": true, "bits_per_codeword": true, "bits_per_mb": true, "blank_value": true, "blbrc": true,
	"block_size": true, "bluray-compat": true, "border_mask": true, "brd_scale": true, "bt": true,
	"bufsize": true, "bug": true, "cavlc": true, "cc_format": true, "center_mix_level": true,
	"center_mixlev": true, "ch_mode": true, "change_field_order": true, "channel_coupling": true,
	"channel_order": true, "cheby": true, "chroma_elim_threshold": true, "chroma_sample_location": true,
	"chromaoffset": true, "chunk_duration": true, "chunk_size": true, "clev": true, "cluster_size_limit": true,
	"cluster_time_limit": true, "cmp": true, "code_size": true, "codebook_search": true, "coder": true,
	"color_primaries": true, "color_range": true, "color_trc": true, "colorspace": true, "comp_duration": true,
	"compression": true, "compression_algo": true, "compression_level": true, "compute_clut": true,
	"compute_edt": true, "cons_noisegen": true, "content": true, "context": true,
	"continue_one_color_thresh": true, "copyright": true, "core_only": true, "corpus-complexity": true,
	"correct_ts_overflow": true, "cpl_start_band": true, "cplxblur": true, "cpu-used": true, "cr_size": true,
	"cr_threshold": true, "crf": true, "crf_max": true, "cues_to_front": true, "custom_stride": true,
	"cutoff": true, "d10_channelcount": true, "dark_mask": true, "dash": true, "dash_track_number": true,
	"data_field": true, "data_partitioning": true, "dblk_idc": true, "dc": true, "dca_adpcm": true, "dct": true,
	"deadline": true, "debug": true, "default_delay": true, "default_fps": true, "default_mode": true,
	"denoise-block-size": true, "denoise-noise-level": true, "dheadphone_mode": true, "dia_size": true,
	"dialnorm": true, "direct-pred": true, "discard_damaged_percentage": true, "distance": true,
	"dither_method": true, "dither_scale": true, "dither_type": true, "dmix_mode": true, "dolbyvision": true,
	"downmix": true, "dpi": true, "dpm": true, "drc_scale": true, "drop-threshold": true,
	"drop_frame_timecode": true, "dst_format": true, "dst_h_chr_pos": true, "dst_range": true,
	"dst_v_chr_pos": true, "dsth": true, "dstw": true, "dsur_mode": true, "dsurex_mode": true,
	"dual_mono_mode": true, "duration_probesize": true, "dvb_substream": true, "ec": true, "effort": true,
	"eia608_extract": true, "empty_hdlr_name": true, "enable-1to4-partitions": true, "enable-ab-partitions": true,
	"enable-angle-delta": true, "enable-cdef": true, "enable-cfl-intra": true, "enable-diff-wtd-comp": true,
	"enable-dist-wtd-comp": true, "enable-dual-filter": true, "enable-filter-intra": true,
	"enable-flip-idtx": true, "enable-global-motion": true, "enable-interinter-wedge": true,
	"enable-interintra-comp": true, "enable-interintra-wedge": true, "enable-intra-edge-filter": true,
	"enable-intrabc": true, "enable-masked-comp": true, "enable-obmc": true, "enable-onesided-comp": true,
	"enable-paeth-intra": true, "enable-palette": true, "enable-rect-partitions": true,
	"enable-reduced-reference-set": true, "enable-ref-frame-mvs": true, "enable-restoration": true,
	"enable-smooth-interintra": true, "enable-smooth-intra": true, "enable-tpl": true, "enable-tx64": true,
	"enable_er": true, "eph": true, "err_detect": true, "error-resilience": true, "error-resilient": true,
	"error_rate": true, "even_rows_fix": true, "exact_rational": true, "exact_rice_parameters": true,
	"export_all": true, "export_side_data": true, "export_xmp": true, "extbrc": true, "extern_huff": true,
	"extra_bits_bug": true, "extra_hw_frames": true, "f_err_detect": true, "f_strict": true, "fast-pskip": true,
	"fastfirstpass": true, "fdebug": true, "fflags": true, "field_order": true, "filmgrain": true,
	"filter_size": true, "filter_type": true, "final_delay": true, "first_pts": true, "fix_teletext_pts": true,
	"flags": true, "flags2": true, "flipped_raw_rgb": true, "flush_packets": true, "flv_full_metadata": true,
	"flv_ignore_prevtag": true, "flv_metadata": true, "flvflags": true, "force_duplicated_matrix": true,
	"force_pcm": true, "forced-idr": true, "forced_idr": true, "forced_subs_only": true, "format": true,
	"format_version": true, "formatprobesize": true, "fpsprobesize": true, "frag_duration": true,
	"frag_interleave": true, "frag_size": true, "fragment_index": true, "frame-parallel": true,
	"frame_duration": true, "frame_pts": true, "frame_size": true, "g": true, "gamma": true, "gifflags": true,
	"gifimage": true, "global_palette": true, "global_quality": true, "gmc": true, "gpb": true, "gpu_copy": true,
	"heavy_compr": true, "height": true, "huffman": true, "hwaccel_flags": true, "i_qfactor": true,
	"i_qoffset": true, "ibias": true, "iblock": true, "ichl": true, "id3v2_version": true, "idct": true,
	"idr_interval": true, "ignore_chapters": true, "ignore_editlist": true, "ignore_length": true,
	"ignore_loop": true, "ignore_readorder": true, "ildctcmp": true, "in_chlayout": true, "in_sample_fmt": true,
	"in_sample_rate": true, "indexmem": true, "int_ref_cycle_dist": true, "int_ref_cycle_size": true,
	"int_ref_qp_delta": true, "int_ref_type": true, "intent": true, "interleaved_read": true,
	"internal_sample_fmt": true, "intra-refresh": true, "intra_dc_precision": true, "intra_penalty": true,
	"intra_vlc": true, "iods_audio_profile": true, "iods_video_profile": true, "is_avc": true, "isf": true,
	"ism_lookahead": true, "isr": true, "iterative_dia_size": true, "jfif": true, "joint_stereo": true,
	"kaiser_beta": true, "keep_ass_markup": true, "keyint_min": true, "kind": true, "lag-in-frames": true,
	"last_pred": true, "lfe_mix_level": true, "linear_interp": true, "live": true, "lmax": true, "lmin": true,
	"look_ahead": true, "look_ahead_depth": true, "look_ahead_downsampling": true, "loop": true,
	"loop_filter_level": true, "loop_filter_sharpness": true, "loro_cmixlev": true, "loro_surmixlev": true,
	"lossless": true, "low_delay_brc": true, "low_power": true, "lowres": true, "lpc_coeff_precision": true,
	"lpc_passes": true, "lpc_type": true, "ltrt_cmixlev": true, "ltrt_surmixlev": true,
	"luma_elim_threshold": true, "lumi_aq": true, "lumi_mask": true, "mapping_family": true,
	"matrix_encoding": true, "max-intra-rate": true, "max_dec_frame_buffering": true, "max_delay": true,
	"max_extra_cb_iterations": true, "max_fps": true, "max_frame_delay": true, "max_frame_size": true,
	"max_frame_size_i": true, "max_frame_size_p": true, "max_gif_delay": true, "max_interleave_delta": true,
	"max_interval": true, "max_order": true, "max_packet_size": true, "max_partition_order": true,
	"max_pixels": true, "max_prediction_order": true, "max_probe_packets": true, "max_qp_b": true,
	"max_qp_i": true, "max_qp_p": true, "max_samples": true, "max_size": true, "max_slice_size": true,
	"max_soft_comp": true, "max_streams": true, "max_strips": true, "max_stts_delta": true, "max_ts_probe": true,
	"maxrate": true, "maxsection-pct": true, "mb_info": true, "mbbrc": true, "mbcmp": true, "mbd": true,
	"mblmax": true, "mblmin": true, "mbs_per_slice": true, "mbtree": true, "me_method": true, "me_quality": true,
	"me_range": true, "memc_only": true, "mepc": true, "mepre": true, "merge_pmt_versions": true,
	"metadata_header_padding": true, "min-gf-interval": true, "min_bpp": true, "min_comp": true,
	"min_delay": true, "min_frag_duration": true, "min_hard_comp": true, "min_partition_order": true,
	"min_prediction_order": true, "min_qp_b": true, "min_qp_i": true, "min_qp_p": true, "min_strips": true,
	"minrate": true, "minsection-pct": true, "mixed-refs": true, "mixing_level": true, "modular": true,
	"moov_size": true, "motion-est": true, "motion_est": true, "mov_gamma": true, "movflags": true,
	"movie_timescale": true, "mpeg_quant": true, "mpegts_copyts": true, "mpegts_flags": true,
	"mpegts_m2ts_mode": true, "mpegts_original_network_id": true, "mpegts_pmt_start_pid": true,
	"mpegts_service_id": true, "mpegts_service_type": true, "mpegts_start_pid": true,
	"mpegts_transport_stream_id": true, "mpv_flags": true, "msbc": true, "multi_dim_quant": true, "muxrate": true,
	"mv0_threshold": true, "mxf_audio_edit_rate": true, "nal-hrd": true, "nal_length_size": true,
	"nit_period": true, "nitris_compat": true, "no_bitstream": true, "no_resync_search": true,
	"noise-sensitivity": true, "noise_reduction": true, "non_deterministic": true, "non_linear_quant": true,
	"non_pcm_mode": true, "noref_gray": true, "nssew": true, "num_capture_buffers": true,
	"num_output_buffers": true, "obmc": true, "ochl": true, "oggpagesize": true, "omit_video_pes_length": true,
	"operating_point": true, "oppoint": true, "optimize_mono": true, "opus_delay": true, "original": true,
	"osf": true, "osr": true, "out_chlayout": true, "out_sample_fmt": true, "out_sample_rate": true,
	"output_sample_bits": true, "output_ts_offset": true, "overshoot-pct": true, "p_mask": true,
	"p_strategy": true, "packet_loss": true, "packet_size": true, "packetsize": true, "page": true,
	"page_duration": true, "pagesize": true, "param0": true, "param1": true, "part": true, "pat_period": true,
	"pattern_type": true, "pcr_period": true, "peak_block_size": true, "peak_format": true, "peak_ppv": true,
	"per_frame_metadata": true, "pes_payload_size": true, "phase_shift": true, "pic_timing_sei": true,
	"plays": true, "postfilter": true, "pre_dia_size": true, "precision": true, "precmp": true, "pred": true,
	"prediction_order": true, "prediction_order_method": true, "preload": true, "probesize": true, "prog": true,
	"ps": true, "psy": true, "qblur": true, "qcomp": true, "qdiff": true, "qm": true, "qmax": true, "qmin": true,
	"qp": true, "qsquish": true, "qtable": true, "quake3_compat": true, "quality": true, "quant_deadzone": true,
	"quant_mat": true, "quantizer_noise_shaping": true, "raw_packet_size": true, "rc-lookahead": true,
	"rc_buf_aggressivity": true, "rc_init_cplx": true, "rc_init_occupancy": true, "rc_lookahead": true,
	"rc_max_vbv_use": true, "rc_min_vbv_use": true, "rc_mode": true, "rc_qmod_amp": true, "rc_qmod_freq": true,
	"rct_search": true, "rdo": true, "real_time": true, "real_time_latency_msec": true,
	"recovery_point_sei": true, "reduced-tx-type-set": true, "refs": true, "remap_mode": true,
	"remap_optimizer": true, "rematrix_maxval": true, "rematrix_precision": true, "rematrix_volume": true,
	"repeat_pps": true, "request_sample_fmt": true, "resample_cutoff": true, "resampler": true,
	"reserve_index_space": true, "reservoir": true, "resync_size": true, "rf64": true, "rle": true, "rmvol": true,
	"room_type": true, "row-mt": true, "rtbufsize": true, "rtpflags": true, "sample_rate": true, "sar": true,
	"sbc_delay": true, "sc_threshold": true, "scan_all_pmts": true, "scan_offset": true, "scenario": true,
	"scplx_mask": true, "screen-content-mode": true, "sdt_period": true, "seek2any": true,
	"seek_streams_individually": true, "sei": true, "seq_disp_ext": true, "serial_offset": true,
	"sharpness": true, "signal_standard": true, "single_sei_nal_unit": true, "sixteen_color_thresh": true,
	"skip_alpha": true, "skip_bottom": true, "skip_cmp": true, "skip_cursor": true, "skip_empty_cb": true,
	"skip_estimate_duration_from_pts": true, "skip_exp": true, "skip_factor": true, "skip_frame": true,
	"skip_frame_thresh": true, "skip_gray": true, "skip_idct": true, "skip_initial_bytes": true,
	"skip_iods": true, "skip_loop_filter": true, "skip_threshold": true, "skip_top": true,
	"skip_unknown_pmt": true, "slev": true, "slice-max-size": true, "slice_height": true, "slice_width": true,
	"slicecrc": true, "slices": true, "slices_h": true, "slices_v": true, "sop": true, "speed": true,
	"speed_level": true, "src_format": true, "src_h_chr_pos": true, "src_range": true, "src_v_chr_pos": true,
	"srch": true, "srcw": true, "ssim": true, "ssim_acc": true, "start_number": true, "start_number_range": true,
	"start_one_color_thresh": true, "start_time_realtime": true, "static-thresh": true,
	"stereo_rematrixing": true, "still-picture": true, "store_user_comments": true, "strftime": true,
	"strict": true, "strict-displaywin": true, "strip_number_adaptivity": true, "structured_slices": true,
	"sub_charenc_mode": true, "subcmp": true, "subfps": true, "subimage": true, "subq": true,
	"surround_mix_level": true, "surround_mixlev": true, "swr_flags": true, "sws_dither": true, "sws_flags": true,
	"syncpoints": true, "tables_version": true, "target_level": true, "tcplx_mask": true, "thread_type": true,
	"threads": true, "thumbnail": true, "tier": true, "tile-columns": true, "tile-rows": true, "tile_cols": true,
	"tile_groups": true, "tile_height": true, "tile_rows": true, "tile_width": true, "tiles": true,
	"timecode_frame_start": true, "tolerance": true, "trans_color": true, "transform_skip": true, "trellis": true,
	"ts_from_file": true, "tsf": true, "tune-content": true, "uchl": true, "udu_sei": true, "umv": true,
	"undershoot-pct": true, "units": true, "update": true, "usage": true, "use-inter-dct-only": true,
	"use-intra-dct-only": true, "use-intra-default-tx-only": true, "use_buggy_lpc": true, "use_editlist": true,
	"use_mfra_for": true, "use_odml": true, "use_stream_ids_as_track_ids": true, "use_tfdt": true,
	"use_wallclock_as_timestamps": true, "used_chlayout": true, "usetoc": true, "variance_aq": true, "vbr": true,
	"video_format": true, "video_size": true, "video_track_timescale": true, "vp8flags": true,
	"wavelet_depth": true, "wavelet_type": true, "weightb": true, "weightp": true, "width": true,
	"write_apetag": true, "write_bext": true, "write_btrt": true, "write_channel_mask": true, "write_crc32": true,
	"write_header": true, "write_id3v1": true, "write_id3v2": true, "write_index": true, "write_mpeg2": true,
	"write_peak": true, "write_prft": true, "write_tmcd": true, "write_xing": true, "x264_build": true,
	"xyb": true,
}
