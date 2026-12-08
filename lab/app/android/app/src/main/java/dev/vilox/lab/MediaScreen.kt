package dev.vilox.lab

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.media.MediaPlayer
import android.widget.ImageView
import android.widget.VideoView
import androidx.compose.foundation.layout.*
import androidx.compose.material3.Button
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext
import java.io.File
import java.io.IOException
import java.util.UUID

@Composable
fun MediaScreen() {
    val context = LocalContext.current
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    var imageRequest by remember { mutableIntStateOf(0) }
    var brokenImage by remember { mutableStateOf(false) }
    var image by remember { mutableStateOf<Bitmap?>(null) }
    var imageState by remember { mutableStateOf("loading") }
    var video by remember { mutableStateOf<VideoView?>(null) }
    var videoState by remember { mutableStateOf("loading") }
    var videoStarted by remember { mutableStateOf(false) }
    var pausedPosition by remember { mutableIntStateOf(0) }

    LaunchedEffect(imageRequest) {
        imageState = "loading"
        try {
            image = withContext(Dispatchers.IO) {
                val data = context.assets.open("lab-poster.png").use { it.readBytes() }
                // A truncated PNG goes through the same real decoder as the valid image.
                val input = if (brokenImage) data.copyOf(12) else data
                BitmapFactory.decodeByteArray(input, 0, input.size)
            }
            imageState = if (image == null) "error" else "ready"
        } catch (_: IOException) { image = null; imageState = "error" }
    }

    LaunchedEffect(video) {
        val view = video ?: return@LaunchedEffect
        val file = File(context.cacheDir, "lab-clip-${UUID.randomUUID()}.mp4")
        try {
            withContext(Dispatchers.IO) {
                context.assets.open("lab-clip.mp4").use { input -> file.outputStream().use { input.copyTo(it) } }
            }
            view.setVideoPath(file.absolutePath)
            // The player owns this cached asset until the screen or native View leaves.
            awaitCancellation()
        } catch (_: IOException) { videoState = "error" }
        finally { file.delete() }
    }

    LaunchedEffect(video, videoState) {
        val view = video ?: return@LaunchedEffect
        while (videoState == "playing") {
            if (view.currentPosition > 0) videoStarted = true
            // Sampling reads player progress; elapsed wall time never manufactures progress.
            delay(50)
        }
    }

    DisposableEffect(lifecycle, video) {
        val view = video
        val observer = LifecycleEventObserver { _, event ->
            if (event == Lifecycle.Event.ON_STOP && view?.isPlaying == true) {
                pausedPosition = view.currentPosition
                if (pausedPosition > 0) videoStarted = true
                view.pause()
                if (!view.isPlaying) videoState = "paused"
            }
        }
        lifecycle.addObserver(observer)
        onDispose { lifecycle.removeObserver(observer) }
    }
    ScrollPage(Modifier.id("lab-media-scroll")) {
        Text("Local PNG and H.264 video, decoded by Android.")
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
            Button(onClick = { brokenImage = false; imageRequest++ }, Modifier.id("lab-media-image-load")) { Text("Load image") }
            Button(onClick = { brokenImage = true; imageRequest++ }, Modifier.id("lab-media-image-break")) { Text("Broken image") }
        }
        Text("Image: $imageState", Modifier.id("lab-media-image-state"))
        AndroidView(
            factory = { ctx -> ImageView(ctx).apply { id("lab-media-image"); scaleType = ImageView.ScaleType.FIT_CENTER; contentDescription = "Local poster" } },
            update = { it.setImageBitmap(image) },
            modifier = Modifier.fillMaxWidth().height(112.dp),
        )
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Button(onClick = {
                video?.let { view ->
                    if (videoState == "ended") { view.seekTo(0); videoStarted = false; pausedPosition = 0 }
                    view.start()
                    if (view.isPlaying) videoState = "playing"
                }
            }, enabled = videoState in listOf("ready", "paused", "ended"), modifier = Modifier.id("lab-media-play")) { Text("Play") }
            Button(onClick = {
                video?.let { view ->
                    pausedPosition = view.currentPosition
                    if (pausedPosition > 0) videoStarted = true
                    view.pause()
                    if (!view.isPlaying) videoState = "paused"
                }
            }, enabled = videoState == "playing", modifier = Modifier.id("lab-media-pause")) { Text("Pause") }
        }
        Text("Video: $videoState", Modifier.id("lab-media-video-state"))
        Text("Video progress: ${if (videoStarted) "started" else "zero"}", Modifier.id("lab-media-progress"))
        AndroidView(
            factory = { ctx ->
                VideoView(ctx).apply {
                    id("lab-media-video")
                    contentDescription = "Local video"
                    setOnPreparedListener {
                        if (videoState == "paused") seekTo(pausedPosition)
                        else if (videoState != "ended") videoState = "ready"
                    }
                    setOnInfoListener { _, what, _ ->
                        if (what == MediaPlayer.MEDIA_INFO_VIDEO_RENDERING_START && isPlaying) videoState = "playing"
                        false
                    }
                    setOnCompletionListener {
                        if (currentPosition > 0) videoStarted = true
                        pausedPosition = 0
                        videoState = "ended"
                    }
                    setOnErrorListener { _, _, _ -> videoState = "error"; true }
                    video = this
                }
            },
            onRelease = { view ->
                view.setOnPreparedListener(null)
                view.setOnInfoListener(null)
                view.setOnCompletionListener(null)
                view.setOnErrorListener(null)
                view.stopPlayback()
                video = null
            },
            modifier = Modifier.fillMaxWidth().height(160.dp),
        )
    }
}
