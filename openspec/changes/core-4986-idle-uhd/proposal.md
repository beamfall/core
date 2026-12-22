# UHD startup (CORE-4986)

## Why

Cold encoding exceeds one second and starting at low resolution delays UHD playback.

## What Changes

Allow an authenticated live UHD request to prepare a short buffer only with no active playback or transcodes. Decline concurrent attempts and unknown activity. Preserve normal playback admission.

## Impact

On-demand UHD transcodes only. Preserve direct play, audio-only and manual quality controls.
