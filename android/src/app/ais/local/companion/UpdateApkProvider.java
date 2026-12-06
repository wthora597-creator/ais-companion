package app.ais.local.companion;

import android.content.ContentProvider;
import android.content.ContentValues;
import android.content.Context;
import android.database.Cursor;
import android.database.MatrixCursor;
import android.net.Uri;
import android.os.ParcelFileDescriptor;
import android.provider.OpenableColumns;
import java.io.File;
import java.io.FileNotFoundException;
import java.util.List;

/**
 * Minimal read-only ContentProvider that exposes verified APK files inside
 * getNoBackupFilesDir()/updates/ strictly to the Android system package
 * installer via temporary URI permission grants (no external FileProvider dep).
 */
public final class UpdateApkProvider extends ContentProvider {
    static final String AUTHORITY = "app.ais.local.companion.updateprovider";

    static Uri uriForApk(String fileName) {
        return new Uri.Builder()
            .scheme("content")
            .authority(AUTHORITY)
            .appendPath("updates")
            .appendPath(fileName)
            .build();
    }

    private File resolveSafeApk(Uri uri) throws FileNotFoundException {
        Context ctx = getContext();
        if (ctx == null || uri == null) throw new FileNotFoundException("Missing context");
        List<String> segments = uri.getPathSegments();
        if (segments.size() != 2 || !"updates".equals(segments.get(0))) {
            throw new FileNotFoundException("Invalid APK path");
        }
        String fileName = segments.get(1);
        if (!fileName.endsWith(".apk") || fileName.contains("/") || fileName.contains("\\")) {
            throw new FileNotFoundException("Invalid APK path");
        }
        try {
            File dir = new File(ctx.getNoBackupFilesDir(), "updates").getCanonicalFile();
            File target = new File(dir, fileName);
            if (!target.getCanonicalFile().equals(target) || !target.isFile()) {
                throw new FileNotFoundException("APK not found");
            }
            return target;
        } catch (Exception e) {
            throw new FileNotFoundException("Cannot resolve APK");
        }
    }

    @Override public boolean onCreate() { return true; }

    @Override public ParcelFileDescriptor openFile(Uri uri, String mode) throws FileNotFoundException {
        if (mode != null && !"r".equals(mode)) {
            throw new SecurityException("Read-only provider");
        }
        return ParcelFileDescriptor.open(resolveSafeApk(uri), ParcelFileDescriptor.MODE_READ_ONLY);
    }

    @Override public String getType(Uri uri) {
        return "application/vnd.android.package-archive";
    }

    @Override public Cursor query(Uri uri, String[] projection, String selection, String[] selectionArgs, String sortOrder) {
        try {
            File file = resolveSafeApk(uri);
            String[] cols = projection != null ? projection : new String[] { OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE };
            MatrixCursor cursor = new MatrixCursor(cols, 1);
            Object[] row = new Object[cols.length];
            for (int i = 0; i < cols.length; i++) {
                if (OpenableColumns.DISPLAY_NAME.equals(cols[i])) row[i] = file.getName();
                else if (OpenableColumns.SIZE.equals(cols[i])) row[i] = file.length();
            }
            cursor.addRow(row);
            return cursor;
        } catch (FileNotFoundException e) {
            return new MatrixCursor(new String[] { OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE }, 0);
        }
    }

    @Override public Uri insert(Uri uri, ContentValues values) { throw new UnsupportedOperationException(); }
    @Override public int delete(Uri uri, String selection, String[] selectionArgs) { throw new UnsupportedOperationException(); }
    @Override public int update(Uri uri, ContentValues values, String selection, String[] selectionArgs) { throw new UnsupportedOperationException(); }
}
