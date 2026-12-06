using System;
using System.Threading;
using System.Windows.Forms;

namespace AisCompanion {
    internal static class DesktopMain {
        private const string InstanceMutexName = "Local\\AisCompanionPrototype";
        private const string ShowWindowEventName = "Local\\AisCompanionShowWindow";

        [STAThread]
        private static void Main(string[] args) {
            bool resumeService = false;
            bool autostart = false;
            string customDataDir = null;
            string customDiagDir = null;
            bool skipSingleInstance = false;

            for (int i = 0; i < args.Length; i++) {
                if (args[i] == "--resume-service") resumeService = true;
                else if (args[i] == "--autostart") autostart = true;
                else if (args[i] == "--isolated") skipSingleInstance = true;
                else if (args[i] == "--data-dir" && i + 1 < args.Length) customDataDir = args[++i];
                else if (args[i] == "--diagnostics-dir" && i + 1 < args.Length) customDiagDir = args[++i];
            }

            if (skipSingleInstance) {
                RunWindow(resumeService, customDataDir, customDiagDir, autostart, false);
                return;
            }

            using (var instance = new Mutex(false, InstanceMutexName)) {
                bool acquired = false;
                try {
                    acquired = instance.WaitOne(1500);
                } catch (AbandonedMutexException) {
                    acquired = true;
                }
                if (!acquired) {
                    try {
                        using (var showSignal = EventWaitHandle.OpenExisting(ShowWindowEventName)) {
                            showSignal.Set();
                        }
                    } catch (Exception) {
                        MessageBox.Show("AIS 本地伴侣已在运行。", "AIS 本地伴侣");
                    }
                    return;
                }
                try {
                    RunWindow(resumeService, customDataDir, customDiagDir, autostart, true);
                } finally {
                    try { instance.ReleaseMutex(); } catch (Exception) {}
                }
            }
        }

        private static void RunWindow(bool resumeService, string dataDir, string diagDir, bool autostart, bool registerSingleInstance) {
            Application.EnableVisualStyles();
            Application.SetCompatibleTextRenderingDefault(false);
            Application.SetHighDpiMode(HighDpiMode.PerMonitorV2);
            Application.Run(new DesktopShellForm(resumeService, dataDir, diagDir, autostart, registerSingleInstance));
        }
    }
}
