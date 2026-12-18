# Prioritize player controls during visual playback

CORE-4757. At 3840 × 2160 a visual and its safety passes can occupy more than a refresh interval. Controls and audio take priority. Briefly defer new background frames during interaction, while preserving the last limited picture and existing geometry and safety handling. Refresh the Oscillux pin once verified release assets are available.
