package io.most.shared

import com.google.android.gms.tasks.Tasks
import com.google.mlkit.vision.common.InputImage
import com.google.mlkit.vision.face.FaceDetection
import com.google.mlkit.vision.face.FaceDetectorOptions
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/**
 * The largest face in the upright image, by ML Kit's bundled face detection model on the device
 * (google-photos.md "Avatars"). Detection only: no landmarks, no classification, no embedding, and
 * nothing is kept.
 */
actual suspend fun findFace(path: String): FaceBox? = findFaces(path).firstOrNull()

actual suspend fun findFaces(path: String): List<FaceBox> = withContext(Dispatchers.Default) {
    val bmp = uprightBitmap(path, 1024) ?: return@withContext emptyList()
    val detector = FaceDetection.getClient(FaceDetectorOptions.Builder()
        .setPerformanceMode(FaceDetectorOptions.PERFORMANCE_MODE_ACCURATE)
        .setLandmarkMode(FaceDetectorOptions.LANDMARK_MODE_NONE)
        .setClassificationMode(FaceDetectorOptions.CLASSIFICATION_MODE_NONE)
        .setContourMode(FaceDetectorOptions.CONTOUR_MODE_NONE)
        .build())
    try {
        val faces = Tasks.await(detector.process(InputImage.fromBitmap(bmp, 0)))
        faces.sortedByDescending { it.boundingBox.width() * it.boundingBox.height() }.map { f ->
            val b = f.boundingBox
            FaceBox(b.exactCenterX() / bmp.width, b.exactCenterY() / bmp.height, b.width().toFloat() / minOf(bmp.width, bmp.height))
        }
    } catch (e: Exception) {
        emptyList()
    } finally {
        detector.close()
        bmp.recycle()
    }
}
