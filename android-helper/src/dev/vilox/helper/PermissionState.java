package dev.vilox.helper;

import android.content.Context;
import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.content.pm.PermissionInfo;
import org.json.JSONObject;

/** Read the permission state for this service's Android user through public APIs. */
final class PermissionState {
    static JSONObject read(Context context, JSONObject request) throws Exception {
        String app = request.getString("appId"), permission = request.getString("permission");
        PackageManager manager = context.getPackageManager();
        PackageInfo info = manager.getPackageInfo(app, PackageManager.GET_PERMISSIONS);
        boolean declared = false;
        if (info.requestedPermissions != null) for (String candidate : info.requestedPermissions) if (candidate.equals(permission)) declared = true;
        if (!declared) throw new IllegalStateException("PERMISSION_NOT_DECLARED");
        PermissionInfo metadata = manager.getPermissionInfo(permission, 0);
        return new JSONObject().put("appId", app).put("permission", permission)
            .put("uid", info.applicationInfo.uid).put("declared", true)
            .put("runtime", (metadata.protectionLevel & PermissionInfo.PROTECTION_MASK_BASE) == PermissionInfo.PROTECTION_DANGEROUS)
            .put("granted", manager.checkPermission(permission, app) == PackageManager.PERMISSION_GRANTED)
            .put("source", "android-package-manager");
    }
}
