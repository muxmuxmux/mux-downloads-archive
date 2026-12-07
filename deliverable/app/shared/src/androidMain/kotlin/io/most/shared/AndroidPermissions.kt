package io.most.shared

import android.content.Context
import android.content.pm.PackageManager

@Suppress("DEPRECATION")
fun Context.declaresPermission(permission: String): Boolean =
    packageManager.getPackageInfo(packageName, PackageManager.GET_PERMISSIONS)
        .requestedPermissions.orEmpty().contains(permission)
