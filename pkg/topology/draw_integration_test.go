package topology

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Exercise the real worker and public store API; no manual preview or fake converter.
func TestOfflineAutomaticDraw(t *testing.T) {
	if os.Getenv("N9E_TEST_DRAW") != "1" {
		t.Skip("requires the offline drawing runtime")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 165*time.Second)
	s := testStore(t)
	stop := s.Start(ctx)
	defer stop()
	defer cancel()
	for _, name := range []string{"alpha", "beta"} {
		file, err := os.Open(filepath.Join("../../docker/offline/draw/testdata", name+".vsdx"))
		require.NoError(t, err)
		v, err := s.AddVersion(ctx, 0, 0, "dev", Metadata{Title: name, Category: "network"}, Upload{Name: name + ".vsdx", Body: file}, nil)
		file.Close()
		require.NoError(t, err)
		require.Equal(t, Converting, v.Status)
		for {
			state, err := s.Get(ctx, v.DiagramID, 1)
			require.NoError(t, err)
			require.NotEqual(t, Failed, state.LatestStatus)
			if state.LatestStatus == Ready {
				require.Equal(t, v.ID, state.Current.ID)
				require.Empty(t, state.Current.PreviewBy)
				f, err := s.Open(state.Current.Preview)
				require.NoError(t, err)
				b, err := io.ReadAll(f)
				f.Close()
				require.NoError(t, err)
				require.True(t, strings.HasPrefix(string(b), "%PDF-"))
				out, err := exec.Command("pdftotext", f.Name(), "-").Output()
				require.NoError(t, err)
				require.Contains(t, string(out), strings.ToUpper(name)+"-1")
				t.Logf("%s: automatic PDF %d bytes %s", name, len(b), state.Current.Preview.SHA256)
				break
			}
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
}
