package notification

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Songmu/flextime"
	slackapi "github.com/slack-go/slack"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestNewSlack(t *testing.T) {
	os.Setenv("SLACK_TOKEN", "slack_token")
	os.Setenv("SLACK_CHANNEL", "C12345678") // channel ID format skips API lookup
	os.Setenv("SLACK_USERNAME", "slack_username")

	expected := slack{
		client:   slackapi.New("slack_token"),
		channel:  "C12345678",
		username: "slack_username",
	}
	actual, err := newSlack()
	assert.NoError(t, err)
	assert.Equal(t, expected.channel, actual.channel)
	assert.Equal(t, expected.username, actual.username)

	os.Unsetenv("SLACK_CHANNEL")
	os.Unsetenv("SLACK_USERNAME")

	actual, err = newSlack()
	assert.NoError(t, err)
	expected = slack{
		client:   slackapi.New("slack_token"),
		channel:  "",
		username: "",
	}
	assert.Equal(t, expected.channel, actual.channel)
	assert.Equal(t, expected.username, actual.username)

	// Test error when token is not set
	os.Unsetenv("SLACK_TOKEN")
	_, err = newSlack()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "please set slack client")
}

func TestNotifyStart(t *testing.T) {
	defaultChannel := "default_channel"
	tests := []struct {
		Name                    string
		startedNotifyChannelEnv string
		succeededChannelEnv     string
		annotations             map[string]string

		expectedChannel string
		notifyCalled    bool
	}{
		{
			"Notify turned off",
			"false",
			"",
			map[string]string{},

			defaultChannel,
			false,
		},
		{
			"Notify suppressed in annotations",
			"true",
			"",
			map[string]string{
				"kube-job-notifier/suppress-started-notification": "true",
			},

			defaultChannel,
			false,
		},
		{
			"Succeeded channel not specifed in environment",
			"true",
			"",
			map[string]string{},

			defaultChannel,
			true,
		},
		{
			"Succeeded channel from environment",
			"true",
			"started-channel",
			map[string]string{},

			"started-channel",
			true,
		},
		{
			"Succeeded channel overwritten in annotations",
			"true",
			"",
			map[string]string{
				"kube-job-notifier/started-channel": "from-annotations",
			},

			"from-annotations",
			true,
		},
	}

	for _, test := range tests {
		t.Run(test.Name, func(t *testing.T) {
			os.Setenv("SLACK_STARTED_NOTIFY", test.startedNotifyChannelEnv)
			os.Setenv("SLACK_SUCCEED_CHANNEL", test.succeededChannelEnv)

			u := "job_notifier"

			mc := &MockSlackClient{}
			if test.notifyCalled {
				mc.On("PostMessage", test.expectedChannel, mock.AnythingOfType("[]slack.MsgOption")).
					Return(test.expectedChannel, "timestamp", nil)
			}

			slack := slack{client: mc, channel: defaultChannel, username: u}

			err := slack.NotifyStart(MessageTemplateParam{
				JobName:     "the-job",
				Annotations: test.annotations,
			})

			assert.NoError(t, err)
			mc.AssertExpectations(t)

			os.Unsetenv("SLACK_STARTED_NOTIFY")
			os.Unsetenv("SLACK_SUCCEED_CHANNEL")
		})
	}
}

func TestNotifySuccess(t *testing.T) {
	defaultChannel := "default_channel"
	tests := []struct {
		Name                     string
		succededNotifyChannelEnv string
		succeededChannelEnv      string
		annotations              map[string]string

		expectedChannel string
		notifyCalled    bool
	}{
		{
			"Notify turned off",
			"false",
			"",
			map[string]string{},

			defaultChannel,
			false,
		},
		{
			"Notify suppressed in annotations",
			"true",
			"",
			map[string]string{
				"kube-job-notifier/suppress-success-notification": "true",
			},

			defaultChannel,
			false,
		},
		{
			"Succeeded channel not specifed in environment",
			"true",
			"",
			map[string]string{},

			defaultChannel,
			true,
		},
		{
			"Succeeded channel from environment",
			"true",
			"succeded-channel",
			map[string]string{},

			"succeded-channel",
			true,
		},
		{
			"Succeeded channel overwritten in annotations",
			"true",
			"",
			map[string]string{
				"kube-job-notifier/success-channel": "from-annotations",
			},

			"from-annotations",
			true,
		},
	}

	for _, test := range tests {
		t.Run(test.Name, func(t *testing.T) {
			os.Setenv("SLACK_SUCCEEDED_NOTIFY", test.succededNotifyChannelEnv)
			os.Setenv("SLACK_SUCCEED_CHANNEL", test.succeededChannelEnv)

			u := "job_notifier"

			mc := &MockSlackClient{}
			if test.notifyCalled {
				mc.On("PostMessage", test.expectedChannel, mock.AnythingOfType("[]slack.MsgOption")).
					Return(test.expectedChannel, "timestamp", nil)
			}

			slack := slack{client: mc, channel: defaultChannel, username: u}

			err := slack.NotifySuccess(MessageTemplateParam{
				JobName:     "the-job",
				Annotations: test.annotations,
			})

			assert.NoError(t, err)
			mc.AssertExpectations(t)

			os.Unsetenv("SLACK_SUCCEEDED_NOTIFY")
			os.Unsetenv("SLACK_SUCCEED_CHANNEL")
		})
	}
}

func TestNotifyFailed(t *testing.T) {
	defaultChannel := "default_channel"
	tests := []struct {
		Name                   string
		failedNotifyChannelEnv string
		failedChannelEnv       string
		annotations            map[string]string

		expectedChannel string
		notifyCalled    bool
	}{
		{
			"Notify turned off",
			"false",
			"",
			map[string]string{},

			defaultChannel,
			false,
		},
		{
			"Notify suppressed in annotations",
			"true",
			"",
			map[string]string{
				"kube-job-notifier/suppress-failed-notification": "true",
			},

			defaultChannel,
			false,
		},
		{
			"Failed channel not specifed in environment",
			"true",
			"",
			map[string]string{},

			defaultChannel,
			true,
		},
		{
			"Failed channel from environment",
			"true",
			"failed-channel",
			map[string]string{},

			"failed-channel",
			true,
		},
		{
			"Failed channel overwritten in annotations",
			"true",
			"",
			map[string]string{
				"kube-job-notifier/failed-channel": "from-annotations",
			},

			"from-annotations",
			true,
		},
	}

	for _, test := range tests {
		t.Run(test.Name, func(t *testing.T) {
			os.Setenv("SLACK_FAILED_NOTIFY", test.failedNotifyChannelEnv)
			os.Setenv("SLACK_FAILED_CHANNEL", test.failedChannelEnv)

			u := "job_notifier"

			mc := &MockSlackClient{}
			if test.notifyCalled {
				mc.On("PostMessage", test.expectedChannel, mock.AnythingOfType("[]slack.MsgOption")).
					Return(test.expectedChannel, "timestamp", nil)
			}

			slack := slack{client: mc, channel: defaultChannel, username: u}

			err := slack.NotifyFailed(MessageTemplateParam{
				JobName:     "the-job",
				Annotations: test.annotations,
			})

			assert.NoError(t, err)
			mc.AssertExpectations(t)

			os.Unsetenv("SLACK_FAILED_NOTIFY")
			os.Unsetenv("SLACK_FAILED_CHANNEL")
		})
	}
}

type MockSlackClient struct {
	mock.Mock
}

func (c *MockSlackClient) PostMessage(channelID string, options ...slackapi.MsgOption) (string, string, error) {
	args := c.Called(channelID, options)
	return args.String(0), args.String(1), args.Error(2)
}

func (c *MockSlackClient) UploadFileContext(ctx context.Context, params slackapi.UploadFileParameters) (file *slackapi.FileSummary, err error) {
	args := c.Called(ctx, params)
	if args.Get(0) == nil {
		return nil, args.Error(1)
	}
	return args.Get(0).(*slackapi.FileSummary), args.Error(1)
}

func (c *MockSlackClient) GetFileInfoContext(ctx context.Context, fileID string, count, page int) (*slackapi.File, []slackapi.Comment, *slackapi.Paging, error) {
	args := c.Called(ctx, fileID, count, page)
	if args.Get(0) == nil {
		return nil, nil, nil, args.Error(3)
	}
	return args.Get(0).(*slackapi.File), args.Get(1).([]slackapi.Comment), args.Get(2).(*slackapi.Paging), args.Error(3)
}

func (c *MockSlackClient) GetConversationsContext(ctx context.Context, params *slackapi.GetConversationsParameters) (channels []slackapi.Channel, nextCursor string, err error) {
	args := c.Called(ctx, params)
	if args.Get(0) == nil {
		return nil, "", args.Error(2)
	}
	return args.Get(0).([]slackapi.Channel), args.String(1), args.Error(2)
}

func TestGetSlackMessage(t *testing.T) {
	mockTime := time.Date(2020, 11, 28, 1, 2, 3, 123456000, time.UTC)
	restore := flextime.Set(mockTime)
	defer restore()
	startTime := &metav1.Time{Time: flextime.Now()}
	completionTime := &metav1.Time{Time: startTime.Add(1 * time.Minute)}
	input := MessageTemplateParam{
		JobName:        "Job",
		CronJobName:    "CronJob",
		Namespace:      "namespace",
		StartTime:      startTime,
		CompletionTime: completionTime,
		ExecutionTime:  0,
		Log:            "Log",
	}

	input.CompletionTime, input.ExecutionTime = input.calculateExecutionTime()

	actual, err := getSlackMessage(input)

	assert.Empty(t, err)
	expect := `
 *CronJobName*: CronJob
 *JobName*: Job
 *Namespace*: namespace
 *StartTime*: 2020/11/28 01:02:03 UTC
 *CompletionTime*: 2020/11/28 01:03:03 UTC
 *ExecutionTime*: 1m0s
 *Loglink*: Log`
	assert.Equal(t, expect, actual)

	mockTime = time.Date(2020, 11, 28, 1, 2, 3, 123456000, time.UTC).
		Add(1*time.Hour + 30*time.Minute + 1*time.Millisecond)

	restore = flextime.Set(mockTime)
	defer restore()

	input = MessageTemplateParam{
		JobName:        "Job",
		CronJobName:    "CronJob",
		Namespace:      "namespace",
		StartTime:      startTime,
		CompletionTime: nil,
		ExecutionTime:  0,
		Log:            "Log",
	}

	input.CompletionTime, input.ExecutionTime = input.calculateExecutionTime()

	actual, err = getSlackMessage(input)
	assert.Empty(t, err)
	expect = `
 *CronJobName*: CronJob
 *JobName*: Job
 *Namespace*: namespace
 *StartTime*: 2020/11/28 01:02:03 UTC
 *CompletionTime*: 2020/11/28 02:32:03 UTC
 *ExecutionTime*: 1h30m0s
 *Loglink*: Log`
	assert.Equal(t, expect, actual)
}

func TestGetSlackChannel(t *testing.T) {
	tests := []struct {
		Name              string
		annotations       map[string]string
		channelAnnotation string
		expected          string
	}{
		{
			"No annotations",
			map[string]string{
				"kube-job-notifier/foo": "bar",
			},
			"kube-job-notifier/success-channel",
			"",
		},
		{
			"Default channel",
			map[string]string{
				"kube-job-notifier/default-channel": "job-alerts",
			},
			"kube-job-notifier/success-channel",
			"job-alerts",
		},
		{
			"Success channel",
			map[string]string{
				"kube-job-notifier/default-channel": "job-alerts",
				"kube-job-notifier/success-channel": "job-alerts-success",
			},
			"kube-job-notifier/success-channel",
			"job-alerts-success",
		},
		{
			"Nil annotation not break",
			nil,
			"kube-job-notifier/suppress-success-notification",
			"",
		},
	}

	for _, test := range tests {
		t.Run(test.Name, func(t *testing.T) {
			result := getSlackChannel(test.annotations, test.channelAnnotation)

			assert.Equal(t, test.expected, result)
		})
	}
}

func TestIsNotificationSuppressed(t *testing.T) {
	tests := []struct {
		Name                   string
		annotations            map[string]string
		suppressAnnotationName string
		expected               bool
	}{
		{
			"No annotations",
			map[string]string{
				"kube-job-notifier/foo": "bar",
			},
			"kube-job-notifier/suppress-success-notification",
			false,
		},
		{
			"Annotation not true",
			map[string]string{
				"kube-job-notifier/suppress-success-notification": "false",
			},
			"kube-job-notifier/suppress-success-notification",
			false,
		},
		{
			"Annotation true",
			map[string]string{
				"kube-job-notifier/suppress-success-notification": "true",
			},
			"kube-job-notifier/suppress-success-notification",
			true,
		},
		{
			"Nil annotation not break",
			nil,
			"kube-job-notifier/suppress-success-notification",
			false,
		},
	}

	for _, test := range tests {
		t.Run(test.Name, func(t *testing.T) {
			result := isNotificationSuppressed(test.annotations, test.suppressAnnotationName)

			assert.Equal(t, test.expected, result)
		})
	}
}

func TestUploadLogChannel(t *testing.T) {
	defaultChannel := "default_channel"
	defaultChannelID := "C0DEFAULT"

	tests := []struct {
		Name              string
		annotations       map[string]string
		lookupChannels    []slackapi.Channel
		expectedChannel   string
		expectedChannelID string
	}{
		{
			"Default channel reuses cached channel ID",
			map[string]string{},
			nil,
			defaultChannel,
			defaultChannelID,
		},
		{
			"Overridden channel name is resolved to its own ID",
			map[string]string{
				"kube-job-notifier/failed-channel": "#job-alerts-failed",
			},
			[]slackapi.Channel{{GroupConversation: slackapi.GroupConversation{
				Conversation: slackapi.Conversation{ID: "C0FAILED"},
				Name:         "job-alerts-failed",
			}}},
			"#job-alerts-failed",
			"C0FAILED",
		},
		{
			"Overridden channel ID is used as is",
			map[string]string{
				"kube-job-notifier/failed-channel": "C0ANNOTATED",
			},
			nil,
			"C0ANNOTATED",
			"C0ANNOTATED",
		},
	}

	for _, test := range tests {
		t.Run(test.Name, func(t *testing.T) {
			os.Setenv("SLACK_FAILED_NOTIFY", "true")
			defer os.Unsetenv("SLACK_FAILED_NOTIFY")

			mc := &MockSlackClient{}
			if test.lookupChannels != nil {
				mc.On("GetConversationsContext", mock.Anything, mock.AnythingOfType("*slack.GetConversationsParameters")).
					Return(test.lookupChannels, "", nil)
			}
			mc.On("UploadFileContext", mock.Anything, mock.MatchedBy(func(p slackapi.UploadFileParameters) bool {
				return p.Channel == test.expectedChannelID
			})).Return(&slackapi.FileSummary{ID: "F123"}, nil)
			mc.On("GetFileInfoContext", mock.Anything, "F123", 0, 0).
				Return(&slackapi.File{Name: "log.txt", Permalink: "https://slack.example/F123"}, []slackapi.Comment(nil), (*slackapi.Paging)(nil), nil)
			mc.On("PostMessage", test.expectedChannel, mock.AnythingOfType("[]slack.MsgOption")).
				Return(test.expectedChannel, "timestamp", nil)

			s := slack{client: mc, channel: defaultChannel, channelID: defaultChannelID}

			err := s.NotifyFailed(MessageTemplateParam{
				JobName:     "the-job",
				Namespace:   "ns",
				Log:         "some log",
				Annotations: test.annotations,
			})

			assert.NoError(t, err)
			mc.AssertExpectations(t)
		})
	}
}

func TestNotifyWhenLogUploadFails(t *testing.T) {
	os.Setenv("SLACK_SUCCEEDED_NOTIFY", "true")
	os.Setenv("SLACK_FAILED_NOTIFY", "true")
	defer os.Unsetenv("SLACK_SUCCEEDED_NOTIFY")
	defer os.Unsetenv("SLACK_FAILED_NOTIFY")

	param := MessageTemplateParam{JobName: "the-job", Namespace: "default", Log: "job log"}

	tests := []struct {
		name   string
		notify func(s slack) error
	}{
		{"success", func(s slack) error { return s.NotifySuccess(param) }},
		{"failed", func(s slack) error { return s.NotifyFailed(param) }},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mc := &MockSlackClient{}
			mc.On("UploadFileContext", mock.Anything, mock.AnythingOfType("slack.UploadFileParameters")).
				Return(nil, errors.New("missing_scope"))
			mc.On("PostMessage", "default_channel", mock.AnythingOfType("[]slack.MsgOption")).
				Return("C123", "timestamp", nil)

			s := slack{client: mc, channel: "default_channel", channelID: "C123", username: "job_notifier"}

			assert.NoError(t, test.notify(s))
			mc.AssertExpectations(t)
		})
	}
}
