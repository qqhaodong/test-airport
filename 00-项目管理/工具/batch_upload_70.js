const fs = require('fs');
const path = require('path');

const STITCH_SDK_PATH = "/Users/quhao/.npm-global/lib/node_modules/@_davideast/stitch-mcp/node_modules/@google/stitch-sdk/dist/src/index.js";
process.env.STITCH_API_KEY = "AQ.Ab8RN6IlGH5W2XsM9O2hXyDp02gs7sDC8pDTfwwdN0drUpsqag";
const PROJECT_ID = "13457694041043482771";

const newlyGenerated = [
  "02_overview_guide_banner.html",
  "04_guide_step1_error.html",
  "06_guide_step2_checking.html",
  "07_guide_step2_kernel_down.html",
  "09_guide_step3_zero_cand.html",
  "10_guide_entry_bar.html",
  "12_nodes_empty.html",
  "19_import_yaml.html",
  "20_import_paste.html",
  "21_runs_running.html",
  "25_report_node_details.html",
  "27_trends_unselected.html",
  "29_export_drawer.html",
  "31_export_service_tab.html",
  "32_export_history_tab.html",
  "33_quick_export_template.html",
  "34_quick_export_select.html",
  "35_quick_export_preview.html",
  "36_export_service_control.html",
  "37_export_service_clients.html",
  "38_export_service_logs.html",
  "39_export_history_table.html",
  "40_export_record_drawer.html",
  "41_settings_general.html",
  "44_schedule_new_modal.html",
  "45_schedule_context_menu.html",
  "48_settings_scoring.html",
  "49_settings_cache.html",
  "51_shell_specimen.html",
  "52_shell_fullscreen.html",
  "53_launch_splash.html",
  "54_gatekeeper_blocked.html",
  "55_startup_timeout.html",
  "56_init_db_error.html",
  "57_kernel_hash_fail.html",
  "58_error_card_service.html",
  "59_error_card_kernel.html",
  "61_tray_checking.html",
  "62_quit_confirm_modal.html",
  "63_state_specimens_matrix.html",
  "64_state_loading_skeleton.html",
  "65_state_loading_progress.html",
  "66_state_loading_timeout.html",
  "67_banner_disconnected.html",
  "68_banner_port_changed.html",
  "69_banner_task_aborted.html",
  "70_banner_readonly.html",
  "71_banner_update.html",
  "72_error_local_service.html",
  "73_error_kernel_check.html",
  "74_error_disk_full.html",
  "75_error_update_rollback.html",
  "76_error_rate_limit.html",
  "77_empty_first.html",
  "78_empty_filtered.html",
  "79_empty_search.html",
  "80_empty_uninspected.html",
  "81_empty_candidates.html",
  "82_empty_no_node_selected.html",
  "83_guide_panel_step1.html",
  "84_guide_panel_step1_fail.html",
  "85_guide_panel_step2.html",
  "86_guide_panel_scope.html",
  "87_guide_panel_speed_test.html",
  "88_guide_panel_checking.html",
  "89_guide_panel_aborted.html",
  "90_guide_panel_kernel_error.html",
  "91_guide_panel_step3.html",
  "92_guide_panel_step3_zero.html",
  "93_state_split_comparison.html"
];

async function main() {
  console.log(`Starting upload of ${newlyGenerated.length} screens to Stitch project ${PROJECT_ID}...`);
  const { stitch } = await import(STITCH_SDK_PATH);
  const project = stitch.project(PROJECT_ID);

  const results = {};
  for (let i = 0; i < newlyGenerated.length; i++) {
    const fname = newlyGenerated[i];
    const fullPath = path.join("06-设计交付/stitch/screens", fname);
    const t0 = Date.now();
    try {
      const res = await project.upload(fullPath);
      const screenId = res[0]?.screenId;
      results[fname] = screenId;
      console.log(`[${i + 1}/${newlyGenerated.length}] Uploaded ${fname} in ${Date.now() - t0}ms -> ID: ${screenId}`);
    } catch (e) {
      console.error(`[${i + 1}/${newlyGenerated.length}] Failed ${fname}:`, e.message);
    }
  }

  fs.writeFileSync('06-设计交付/stitch/uploaded_70_map.json', JSON.stringify(results, null, 2));
  console.log('Upload finished! Map saved to 06-设计交付/stitch/uploaded_70_map.json');

  const finalScreens = await project.screens();
  console.log(`\n>>> Final total screens in Stitch project ${PROJECT_ID}: ${finalScreens.length}`);
}

main().catch(console.error);
