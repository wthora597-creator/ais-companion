package app.ais.local.companion;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

/**
 * Handles post-reboot and post-upgrade configuration restoration cleanly within
 * Android foreground-service restrictions. Never claims guaranteed background
 * autostart when OS policy forbids starting a specialUse FGS from background;
 * instead records deferred recovery so the next app open restores seamlessly.
 */
public final class BootRecoveryReceiver extends BroadcastReceiver {
    @Override
    public void onReceive(Context context, Intent intent) {
        if (context == null || intent == null) return;
        String action = intent.getAction();
        if (!Intent.ACTION_BOOT_COMPLETED.equals(action) && !Intent.ACTION_MY_PACKAGE_REPLACED.equals(action)) {
            return;
        }
        Context app = context.getApplicationContext();
        // Verify stored config and accounts remain readable after reboot / in-place upgrade.
        ConfigVault.ServiceConfig cfg = ConfigVault.loadServiceConfig(app);
        boolean shouldRestore = CompanionService.wasRunning(app) &&
            (Intent.ACTION_MY_PACKAGE_REPLACED.equals(action) || cfg.restoreAfterBoot);
        if (!shouldRestore) return;
        try {
            app.startForegroundService(new Intent(app, CompanionService.class).setAction(CompanionService.START));
        } catch (RuntimeException restricted) {
            // Android 14/15/16 may restrict starting specialUse FGS from BOOT_COMPLETED.
            // Record deferred state honestly so MainActivity can restore immediately on launch.
            app.getSharedPreferences("companion-service", Context.MODE_PRIVATE)
                .edit()
                .putBoolean("boot_recovery_deferred", true)
                .commit();
        }
    }
}
