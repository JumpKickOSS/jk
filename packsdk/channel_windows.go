package packsdk

import "os"

// openChannelFile opens the channel's file name, a named pipe.
func openChannelFile(name string, flag int) (*os.File, error) { return os.OpenFile(name, flag, 0) }
