// Builds the game for the browser (WebGL) for itch.io.
// conventions/itch/build.sh copies this file into Assets/ for one run of the
// Editor and removes it again afterwards; it is never part of the project.
//
// The scenes are the enabled scenes of the build. itch.io serves the files
// as they are, without saying they are compressed, so the build is gzip
// compressed with the decompression fallback: the player unpacks the files
// itself. Both settings are put back after the build, so the project's own
// settings do not change.
#if UNITY_EDITOR
using System;
using System.Linq;
using UnityEditor;
using UnityEditor.Build.Reporting;
using UnityEngine;

public static class MaestroItchBuild
{
    public static void Run()
    {
        int code = 1;
        try
        {
            code = Build() ? 0 : 1;
        }
        catch (Exception e)
        {
            Debug.LogError("MaestroItchBuild: " + e);
        }
        EditorApplication.Exit(code);
    }

    static bool Build()
    {
        string output = Environment.GetEnvironmentVariable("ITCH_OUT_ABS");
        if (string.IsNullOrEmpty(output))
        {
            Debug.LogError("MaestroItchBuild: ITCH_OUT_ABS is not set; run conventions/itch/build.sh.");
            return false;
        }
        string[] scenes = EditorBuildSettings.scenes.Where(s => s.enabled).Select(s => s.path).ToArray();
        if (scenes.Length == 0)
        {
            Debug.LogError("MaestroItchBuild: the build has no scenes. Add the game's scenes to the scene list of the build (File > Build Profiles) and commit ProjectSettings/EditorBuildSettings.asset.");
            return false;
        }

        WebGLCompressionFormat compression = PlayerSettings.WebGL.compressionFormat;
        bool fallback = PlayerSettings.WebGL.decompressionFallback;
        try
        {
            PlayerSettings.WebGL.compressionFormat = WebGLCompressionFormat.Gzip;
            PlayerSettings.WebGL.decompressionFallback = true;
            var options = new BuildPlayerOptions
            {
                scenes = scenes,
                locationPathName = output,
                target = BuildTarget.WebGL,
                targetGroup = BuildTargetGroup.WebGL,
                options = BuildOptions.None,
            };
            BuildReport report = BuildPipeline.BuildPlayer(options);
            BuildSummary sum = report.summary;
            Debug.Log("MaestroItchBuild: " + sum.result + ", " + scenes.Length + " scenes, " +
                (sum.totalSize / (1024 * 1024)) + " MB, " + sum.totalErrors + " errors, in " + sum.totalTime);
            if (sum.result != BuildResult.Succeeded)
            {
                foreach (var step in report.steps)
                    foreach (var m in step.messages.Where(m => m.type == LogType.Error || m.type == LogType.Exception))
                        Debug.LogError("MaestroItchBuild: " + m.content);
                return false;
            }
            return true;
        }
        finally
        {
            PlayerSettings.WebGL.compressionFormat = compression;
            PlayerSettings.WebGL.decompressionFallback = fallback;
        }
    }
}
#endif
