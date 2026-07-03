BIN := bin
HELPER := $(BIN)/cf-helper
DAEMON := $(BIN)/calendar-forced

.PHONY: all clean run test-warn test-urgent install uninstall

all: $(HELPER) $(DAEMON)

$(HELPER): helper.swift | $(BIN)
	swiftc -O -o $(HELPER) helper.swift -framework Cocoa -framework EventKit
	# Ad-hoc sign with a stable identifier so the Calendar (TCC) grant survives rebuilds.
	codesign --force --sign - --identifier ca.blue-giraffe.cf-helper $(HELPER)

$(DAEMON): main.go go.mod | $(BIN)
	go build -o $(DAEMON) .

$(BIN):
	mkdir -p $(BIN)

run: all
	./$(DAEMON)

# Feel the alerts without waiting for a real meeting.
test-warn: $(HELPER) $(DAEMON)
	./$(DAEMON) -test-alert warn

test-urgent: $(HELPER) $(DAEMON)
	./$(DAEMON) -test-alert urgent

clean:
	rm -rf $(BIN)

# Install/uninstall as a LaunchAgent (starts at login, restarts if it crashes).
PLIST := $(HOME)/Library/LaunchAgents/ca.blue-giraffe.calendar-forced.plist

install: all
	@mkdir -p $(HOME)/Library/LaunchAgents
	@sed "s|__DAEMON__|$(CURDIR)/$(DAEMON)|g; s|__HELPER__|$(CURDIR)/$(HELPER)|g; s|__DIR__|$(CURDIR)|g" \
		launchagent/ca.blue-giraffe.calendar-forced.plist.tmpl > $(PLIST)
	launchctl unload $(PLIST) 2>/dev/null || true
	launchctl load $(PLIST)
	@echo "loaded $(PLIST)"

uninstall:
	launchctl unload $(PLIST) 2>/dev/null || true
	rm -f $(PLIST)
	@echo "removed $(PLIST)"
